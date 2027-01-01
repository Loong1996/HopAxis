package io.hopaxis.mobile;

import java.io.IOException;
import java.net.URL;
import java.net.URLConnection;
import java.net.URLStreamHandler;
import java.security.cert.Certificate;
import javax.net.ssl.HttpsURLConnection;

public class androidSecurity {
    // Stand-in for a controller. Do not open a socket, even if an assertion fails.
    private static int status = 200;
    private static String version = PanelVersion.SHA256;
    private static boolean closed;
    private static final class Mock extends HttpsURLConnection {
        Mock(URL url) { super(url); }
        public void connect() {}
        public void disconnect() { closed = true; }
        public boolean usingProxy() { return false; }
        public String getCipherSuite() { throw new AssertionError(); }
        public Certificate[] getLocalCertificates() { throw new AssertionError(); }
        public Certificate[] getServerCertificates() { throw new AssertionError(); }
        @Override public int getResponseCode() throws IOException {
            assert url.toString().equals("https://panel.lan:9810/admin");
            assert "HEAD".equals(getRequestMethod());
            assert "HopAxisMobile/1".equals(getRequestProperty("User-Agent"));
            assert !getUseCaches() && !getInstanceFollowRedirects();
            assert getConnectTimeout() > 0 && getReadTimeout() > 0;
            assert getRequestProperty("Cookie") == null && getRequestProperty("Authorization") == null;
            if (status == 0) throw new IOException("offline");
            return status;
        }
        @Override public String getHeaderField(String name) {
            assert name.equals("X-HopAxis-UI-SHA256");
            return version;
        }
    }

    public static void main(String[] args) throws IOException {
        URL.setURLStreamHandlerFactory(protocol -> new URLStreamHandler() {
            @Override protected URLConnection openConnection(URL url) {
                assert protocol.equals("https");
                return new Mock(url);
            }
        });
        Controller c = Controller.parse("https://panel.lan:9810");
        PanelBundle b = new PanelBundle(c);
        String root = c.origin + "/";
        assert b.route(root + "admin", "GET", true) == null;
        assert PanelBundle.BLOCKED.equals(b.route(root, "GET", true));
        status = 302;
        assert !b.probe() && closed;
        status = 200;
        version = null;
        assert !b.probe();
        version = PanelVersion.SHA256;
        assert b.probe();
        assert "index.html".equals(b.route(root + "admin#routes", "GET", true));
        assert "assets/app.js".equals(b.route(root + "assets/app.js", "GET", false));
        assert "assets/apps.js".equals(b.route(root + "assets/apps.js", "GET", false));
        // Exercise the native allowlist with the packaged files, including
        // React's deferred renderer, before checking invalid paths below.
        if (args.length > 0) {
            try (java.util.zip.ZipFile apk = new java.util.zip.ZipFile(args[0])) {
                java.util.Enumeration<? extends java.util.zip.ZipEntry> entries = apk.entries();
                while (entries.hasMoreElements()) {
                    String name = entries.nextElement().getName();
                    if (!name.startsWith("assets/panel/assets/")) continue;
                    String path = name.substring("assets/panel/".length());
                    assert path.equals(b.route(root + path, "GET", false)) : path;
                    assert !PanelBundle.mime(path).equals("text/html") : path;
                }
            }
        }
        assert b.route(root + "api/v2/state", "GET", false) == null;
        assert b.route(root + "api/v2/login", "POST", false) == null;
        assert b.route(root + "assets/qinglan.png", "GET", false) == null;
        assert PanelBundle.BLOCKED.equals(b.route(root + "assets/qinglan.png", "POST", false));
        assert PanelBundle.BLOCKED.equals(b.route(root + "assets/other.png", "GET", false));
        for (String bad : new String[]{"https://panel.lan/assets/app.js", "http://panel.lan:9810/",
                root + "assets/../index.html", root + "assets/%2e%2e/app.js", root + "assets/app.js?v=1",
                root + "assets/app.js#x", root + "assets/file.json", root + "api/v1/state"}) {
            assert PanelBundle.BLOCKED.equals(b.route(bad, "GET", false));
        }
        assert PanelBundle.BLOCKED.equals(b.route(root + "admin", "POST", true));
        assert PanelBundle.BLOCKED.equals(b.route(root + "assets/app.js", "POST", false));
        assert "no-store".equals(PanelBundle.headers().get("Cache-Control"));
        assert PanelBundle.headers().get("Content-Security-Policy").contains("connect-src 'self'");
        status = 0;
        closed = false;
        assert !b.probe() && closed;
        status = 200;
        version = "other";
        assert !b.probe();
        assert b.route(root + "assets/app.js", "GET", false) == null;
        assert PanelBundle.BLOCKED.equals(b.route("https://other.lan/", "GET", true));
        assert new PanelBundle(c).route(root + "admin", "GET", true) == null;

        PanelBundle portal = new PanelBundle(c.entry(true));
        closed = false;
        assert !portal.probe() && !closed;
        assert !portal.select(200, PanelVersion.SHA256);
        assert portal.route(root + "portal", "GET", true) == null;
        assert portal.route(root + "api/v2/portal/mobile", "GET", false) == null;
        assert PanelBundle.BLOCKED.equals(portal.route(root, "GET", true));
        assert PanelBundle.BLOCKED.equals(portal.route(root + "portal", "POST", true));
        assert IconPalette.query(c.entry(true)).contains("location.pathname!=='/portal'");
        DeviceLock lock = new DeviceLock(false);
        assert !lock.begin(DeviceLock.Action.ENABLE, false);
        assert lock.begin(DeviceLock.Action.ENABLE, true);
        assert !lock.finish(false, null);
        assert !lock.enabled();
        assert lock.begin(DeviceLock.Action.ENABLE, true);
        assert lock.finish(true, enabled -> enabled);
        assert lock.enabled() && !lock.locked();
        lock.background();
        assert lock.locked();
        assert !lock.begin(DeviceLock.Action.DISABLE, true);
        assert lock.begin(DeviceLock.Action.UNLOCK, true);
        assert !lock.begin(DeviceLock.Action.UNLOCK, true);
        assert !lock.finish(false, null) && lock.locked();
        assert !lock.finish(true, null) && lock.locked();
        assert lock.begin(DeviceLock.Action.UNLOCK, true);
        lock = new DeviceLock(true); // process recreation while waiting
        assert !lock.finish(true, null) && lock.locked();
        assert lock.begin(DeviceLock.Action.UNLOCK, true);
        assert lock.finish(true, null) && !lock.locked();
        assert lock.begin(DeviceLock.Action.DISABLE, true);
        lock.background();
        assert !lock.finish(true, enabled -> false) && lock.locked();
        assert lock.begin(DeviceLock.Action.UNLOCK, true);
        assert lock.finish(true, null);
        assert lock.begin(DeviceLock.Action.DISABLE, true);
        assert lock.finish(true, enabled -> !enabled);
        lock.background();
        assert !lock.enabled() && !lock.locked();
        System.out.println("Android bundle selection, request isolation and device lock passed");
    }
}
