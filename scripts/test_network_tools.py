"""Assemble a throw-away local ARM64 test image. Never pull or install.

The caller provides an official Bookworm InRelease, signed Packages.xz and
the matching .deb files. Verify independently in the local Debian base
image. Read only explicitly listed regular ELF files, never package scripts.
No host executable or dependency is changed. The image has no shared tag.
"""
from contextlib import contextmanager
import hashlib
import io
import lzma
import os
from pathlib import Path
import re
import secrets
import subprocess as sp
import tarfile
import tempfile

import test_selfservice_next as lab

PACKAGES={
    'iperf3':{'usr/bin/iperf3':'usr/bin/iperf3'},
    'libiperf0':{'usr/lib/aarch64-linux-gnu/libiperf.so.0.0.0':'usr/lib/aarch64-linux-gnu/libiperf.so.0'},
    'libjansson4':{'usr/lib/aarch64-linux-gnu/libjansson.so.4.14.0':'usr/lib/aarch64-linux-gnu/libjansson.so.4'},
    'libncurses6':{'lib/aarch64-linux-gnu/libncurses.so.6.4':'usr/lib/aarch64-linux-gnu/libncurses.so.6'},
    'libsctp1':{'usr/lib/aarch64-linux-gnu/libsctp.so.1.0.19':'usr/lib/aarch64-linux-gnu/libsctp.so.1'},
    'libssl3':{'usr/lib/aarch64-linux-gnu/libcrypto.so.3':'usr/lib/aarch64-linux-gnu/libcrypto.so.3',
               'usr/lib/aarch64-linux-gnu/libssl.so.3':'usr/lib/aarch64-linux-gnu/libssl.so.3'},
    'mtr-tiny':{'usr/bin/mtr':'usr/bin/mtr','usr/bin/mtr-packet':'usr/bin/mtr-packet'},
    'traceroute':{'usr/bin/traceroute.db':'usr/bin/traceroute.db'},
}
RESTRICT=['--network','none','--read-only','--pull','never','--cap-drop','ALL','--security-opt',
          'no-new-privileges','--pids-limit','32','--memory','192m','--user','65532:65532']

def container(image,folder,*cmd):
    call=['docker','run','--rm',*RESTRICT,'--mount','type=bind,source='+str(folder)+',target=/proof,readonly',
          '--entrypoint',cmd[0],image,*cmd[1:]]
    return sp.run(call,check=True,capture_output=True,timeout=45).stdout

def verified_payload(base,folder):
    folder=folder.resolve()
    assert not any(c in str(folder) for c in ',\r\n"')
    report=container(base,folder,'/usr/bin/gpgv','--status-fd','1','--keyring',
                     '/usr/share/keyrings/debian-archive-keyring.gpg','/proof/InRelease').decode()
    assert 'VALIDSIG 4D64FEC119C2029067D6E791F8D2585B8783D481 ' in report
    assert 'VALIDSIG 4CB50190207B4758A3F73A796ED0E7B82643E131 ' in report
    index=(folder/'Packages.xz').read_bytes()
    digest=hashlib.sha256(index).hexdigest()
    release=(folder/'InRelease').read_text()
    assert re.search(r'^ '+digest+' +'+str(len(index))+r' main/binary-arm64/Packages.xz$',release,re.M)
    assert 'Codename: bookworm\n' in release
    found=set()
    for block in lzma.decompress(index).decode().split('\n\n'):
        name=block.split('\n',1)[0].removeprefix('Package: ')
        if name not in PACKAGES:continue
        meta=dict(row.split(': ',1) for row in block.splitlines() if not row.startswith(' ') and ': ' in row)
        filename=Path(meta['Filename']).name
        f=folder/filename
        assert not f.is_symlink() and f.is_file() and f.stat().st_size==int(meta['Size'])<5*1024*1024
        assert meta['Architecture']=='arm64' and hashlib.sha256(f.read_bytes()).hexdigest()==meta['SHA256']
        blob=container(base,folder,'/usr/bin/dpkg-deb','--fsys-tarfile','/proof/'+filename)
        with tarfile.open(fileobj=io.BytesIO(blob),mode='r:') as tar:
            for source,target in PACKAGES[name].items():
                item=tar.getmember('./'+source)
                assert item.isfile() and item.size<10*1024*1024
                data=tar.extractfile(item).read()
                assert data.startswith(b'\x7fELF')
                yield target,data
        found.add(name)
    assert found==set(PACKAGES)

@contextmanager
def tool_image(args):
    if not args.debian:
        yield None
        return
    endpoint=os.getenv('DOCKER_HOST') or lab.docker('context','inspect',lab.docker('context','show'),
                                                 '--format','{{.Endpoints.docker.Host}}')
    assert endpoint.startswith('unix:///') and Path(endpoint[7:]).is_socket()
    original=lab.IMAGE
    base=lab.docker('image','inspect',original,'--format','{{.Id}}')
    assert lab.docker('image','inspect',base,'--format','{{.Architecture}}')=='arm64'
    with tempfile.TemporaryDirectory(dir=args.work) as tmp:
        archive=Path(tmp)/'tools.tar'
        root=lab.docker('create',*RESTRICT,'--entrypoint','/bin/true',base)
        try:
            sp.run(['docker','export','-o',str(archive),root],check=True,capture_output=True,timeout=90)
        finally:
            lab.docker('rm',root)
        with tarfile.open(archive,'a') as out:
            for name,content in verified_payload(base,args.debian):
                info=tarfile.TarInfo(name)
                info.size=len(content)
                info.mode=0o555 if name.startswith('usr/bin/') else 0o444
                info.uid=info.gid=0
                out.addfile(info,io.BytesIO(content))
        image=lab.docker('import','--change','LABEL hopaxis-isolated-test='+secrets.token_hex(16),
                         '--change','ENV PATH=/usr/local/bin:/usr/bin:/usr/sbin:/bin:/sbin',str(archive))
        assert re.fullmatch('sha256:[0-9a-f]{64}',image)
        try:
            lab.IMAGE=image
            version=lab.docker('run','--rm',*RESTRICT,'--entrypoint','/usr/bin/iperf3',image,'--version')
            assert version.startswith('iperf 3.')
            yield version.splitlines()[0]
        finally:
            lab.IMAGE=original
            lab.docker('image','rm',image)
