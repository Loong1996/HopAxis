package io.hopaxis.mobile;

import java.io.IOException;
import java.net.URL;
import java.util.HashMap;
import java.util.Map;
import javax.net.ssl.HttpsURLConnection;

/** One choice of resource set per top-level navigation. No API or session data in the bundle. */
final class PanelBundle {
    static final String HEADER = "X-HopAxis-UI-SHA256";
    // Client identification only. The /admin path selects the console.
    static final String USER_AGENT = "HopAxisMobile/1";
    static final String BLOCKED = "";
    private final Controller controller;
    private volatile boolean local;

    PanelBundle(Controller controller) { this.controller = controller; }

    // Called on a WebView interception thread, never on the main thread.
    boolean probe() {
        if (controller.portal) return false; // The APK contains only the admin shell.
        HttpsURLConnection request = null;
        try {
            request = (HttpsURLConnection) new URL(controller.origin + controller.path()).openConnection();
            request.setRequestMethod("HEAD");
            request.setRequestProperty("User-Agent", USER_AGENT);
            request.setInstanceFollowRedirects(false);
            request.setUseCaches(false);
            request.setConnectTimeout(3000);
            request.setReadTimeout(3000);
            return select(request.getResponseCode(), request.getHeaderField(HEADER));
        } catch (IOException error) {
            return select(0, null); // WebView will perform normal HTTPS validation and show errors.
        } finally {
            if (request != null) request.disconnect();
        }
    }

    boolean select(int status, String fingerprint) {
        local = !controller.portal && status == 200 && PanelVersion.SHA256.equals(fingerprint);
        return local;
    }

    // null = normal HTTPS request. Empty = deny. Otherwise a relative path inside the APK.
    String route(String url, String method, boolean main) {
        if (!controller.allows(url, main)) return BLOCKED;
        if (main && !"GET".equals(method)) return BLOCKED;
        if (!local) return null;
        if (main) return "index.html";
        int slash = url.indexOf('/', "https://".length());
        if (slash < 0) return BLOCKED;
        String path = url.substring(slash);
        if (path.startsWith("/api/v2/")) return null;
        // This optional artwork is loaded on demand from the same controller.
        if ("GET".equals(method) && path.equals("/assets/qinglan.png")) return null;
        if ("GET".equals(method) && path.matches("/assets/(?:[a-zA-Z0-9_-]+/)*[a-zA-Z0-9_-]+\\.(js|css|svg)"))
            return path.substring(1);
        return BLOCKED;
    }

    static String mime(String path) {
        if (path.endsWith(".js")) return "text/javascript";
        if (path.endsWith(".css")) return "text/css";
        if (path.endsWith(".svg")) return "image/svg+xml";
        return "text/html";
    }

    static Map<String, String> headers() {
        Map<String, String> headers = new HashMap<>();
        headers.put("Cache-Control", "no-store");
        headers.put("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; "
                + "img-src 'self'; connect-src 'self'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'");
        headers.put("X-Content-Type-Options", "nosniff");
        headers.put("X-Frame-Options", "DENY");
        headers.put("Referrer-Policy", "no-referrer");
        headers.put("Permissions-Policy", "camera=(), microphone=(), geolocation=()");
        return headers;
    }
}
