package io.hopaxis.mobile;

import java.nio.file.Files;
import java.nio.file.Paths;
import java.nio.charset.StandardCharsets;

/** Pass the exact generated WebView expressions to the isolated JS test. */
public final class AndroidPortal {
    public static void main(String[] args) throws Exception {
        Controller site = Controller.parse("https://127.0.0.1:9443");
        PortalProbe probe = new PortalProbe();
        try {
            probe.start(site);
            throw new AssertionError("accepted admin view");
        } catch (IllegalArgumentException expected) {}
        assert "denied".equals(PortalProbe.value("\"denied\""));
        assert "error".equals(PortalProbe.value(null));
        assert "error".equals(PortalProbe.value("[]"));
        assert "".equals(PortalProbe.value("\"\""));
        Files.write(Paths.get(args[0], "start.js"), probe.start(site.entry(true)).getBytes(StandardCharsets.UTF_8));
        Files.write(Paths.get(args[0], "collect.js"), probe.collect().getBytes(StandardCharsets.UTF_8));
    }
}
