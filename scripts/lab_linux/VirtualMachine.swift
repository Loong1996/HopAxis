import Darwin
import Foundation
import Virtualization

// Boot only an EFI disk and a NoCloud seed. There is deliberately no network
// attachment, file sharing, host socket listener, display or shell console.
// The only host endpoint forwards local TCP to the guest's SSH VSOCK service.
func fail(_ detail: String) -> Never {
    FileHandle.standardError.write(Data((detail + "\n").utf8))
    exit(1)
}

func file(_ name: String) -> URL {
    URL(fileURLWithPath: FileManager.default.currentDirectoryPath).appendingPathComponent(name)
}

func copyStream(_ from: Int32, _ to: Int32) {
    var buffer = [UInt8](repeating: 0, count: 65536)
    while true {
        let n = read(from, &buffer, buffer.count)
        if n < 0 && errno == EINTR { continue }
        if n <= 0 { break }
        var offset = 0
        while offset < n {
            let written = buffer.withUnsafeBytes {
                write(to, $0.baseAddress!.advanced(by: offset), n - offset)
            }
            if written < 0 && errno == EINTR { continue }
            if written <= 0 { return }
            offset += written
        }
    }
    shutdown(to, SHUT_WR)
}

func bridge(_ client: Int32, _ socket: VZVirtioSocketConnection) {
    let guest = socket.fileDescriptor
    _ = fcntl(guest, F_SETFL, fcntl(guest, F_GETFL) & ~O_NONBLOCK)
    let queue = DispatchQueue.global(qos: .userInitiated)
    let wait = DispatchGroup()
    queue.async(group: wait) { copyStream(client, guest) }
    queue.async(group: wait) { copyStream(guest, client) }
    wait.notify(queue: .main) {
        socket.close()
        close(client)
    }
}

func listenForSSH(_ vm: VZVirtualMachine, port: UInt16) -> DispatchSourceRead {
    let fd = socket(AF_INET, SOCK_STREAM, 0)
    guard fd >= 0 else { fail("Cannot open listener") }
    var local = sockaddr_in()
    local.sin_len = UInt8(MemoryLayout<sockaddr_in>.size)
    local.sin_family = sa_family_t(AF_INET)
    local.sin_addr.s_addr = inet_addr("127.0.0.1")
    local.sin_port = port.bigEndian
    var enabled: Int32 = 1
    setsockopt(fd, SOL_SOCKET, SO_REUSEADDR, &enabled, socklen_t(MemoryLayout<Int32>.size))
    let bound = withUnsafePointer(to: &local) {
        $0.withMemoryRebound(to: sockaddr.self, capacity: 1) {
            Darwin.bind(fd, $0, socklen_t(MemoryLayout<sockaddr_in>.size))
        }
    }
    guard bound == 0 && listen(fd, 16) == 0 else { fail("Cannot bind SSH on 127.0.0.1:\(port)") }
    _ = fcntl(fd, F_SETFL, O_NONBLOCK)
    let source = DispatchSource.makeReadSource(fileDescriptor: fd, queue: .main)
    source.setEventHandler {
        let client = accept(fd, nil, nil)
        guard client >= 0 else { return }
        _ = fcntl(client, F_SETFL, fcntl(client, F_GETFL) & ~O_NONBLOCK)
        guard vm.state == .running, let vsock = vm.socketDevices.first as? VZVirtioSocketDevice else {
            close(client)
            return
        }
        vsock.connect(toPort: 2222) { result in
            switch result {
            case .success(let connection): bridge(client, connection)
            case .failure: close(client)
            }
        }
    }
    source.resume()
    return source
}

final class Lifecycle: NSObject, VZVirtualMachineDelegate {
    func guestDidStop(_ virtualMachine: VZVirtualMachine) { exit(0) }
    func virtualMachine(_ virtualMachine: VZVirtualMachine, didStopWithError error: Error) {
        fail("Guest stopped: \(error)")
    }
}

guard CommandLine.arguments.count == 3, let port = UInt16(CommandLine.arguments[1]),
      let memory = UInt64(CommandLine.arguments[2]), (768...4096).contains(memory),
      port >= 1024 else { fail("Usage: linux-vm SSH_PORT MEMORY_MIB") }
guard VZVirtualMachine.isSupported else { fail("Apple Virtualization is unavailable") }
signal(SIGPIPE, SIG_IGN)
let config = VZVirtualMachineConfiguration()
config.cpuCount = 2
config.memorySize = memory * 1024 * 1024
let boot = VZEFIBootLoader()
let nvram = file("efi.dat")
if FileManager.default.fileExists(atPath: nvram.path) {
    boot.variableStore = VZEFIVariableStore(url: nvram)
} else {
    boot.variableStore = try VZEFIVariableStore(creatingVariableStoreAt: nvram)
}
config.bootLoader = boot
config.entropyDevices = [VZVirtioEntropyDeviceConfiguration()]
config.socketDevices = [VZVirtioSocketDeviceConfiguration()]
config.networkDevices = []
config.storageDevices = try ["disk.raw", "seed.iso"].map { name in
    let disk = try VZDiskImageStorageDeviceAttachment(url: file(name), readOnly: name == "seed.iso")
    return VZVirtioBlockDeviceConfiguration(attachment: disk)
}
let console = VZVirtioConsoleDeviceSerialPortConfiguration()
console.attachment = try VZFileSerialPortAttachment(url: file("console.log"), append: true)
config.serialPorts = [console]
try config.validate()
let vm = VZVirtualMachine(configuration: config)
let delegate = Lifecycle()
vm.delegate = delegate
let listener = listenForSSH(vm, port: port)
vm.start { result in
    if case .failure(let error) = result { fail("Cannot start guest: \(error)") }
}
dispatchMain()
