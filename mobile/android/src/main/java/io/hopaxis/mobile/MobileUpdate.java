package io.hopaxis.mobile;

import java.io.IOException;
import java.io.InputStream;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.util.HashMap;
import java.util.Map;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import javax.net.ssl.HttpsURLConnection;

/** A controller can announce a release, never choose a download host, file or command. */
final class MobileUpdate {
    private static final String RELEASES = "https://github.com/Loong1996/HopAxis/releases/";
    private static final Pattern TAG = Pattern.compile("v2\\.(0|[1-9][0-9]{0,3})\\.(0|[1-9][0-9]{0,3})");
    private static final int MAX_BYTES = 4096;
    private static final MobileUpdate UNAVAILABLE = new MobileUpdate(null, "控制器未提供可用的版本信息。");
    private static final MobileUpdate EMPTY = new MobileUpdate(null, "控制器暂无 Android 版本信息。");
    final String available;
    final String message;
    final boolean unsigned;

    private MobileUpdate(String available, String message) {
        this(available, message, false);
    }

    private MobileUpdate(String available, String message, boolean unsigned) {
        this.unsigned = unsigned;
        this.available = available;
        this.message = message;
    }

    String releasePage() {
        return RELEASES + (available == null ? "latest" : "tag/" + available);
    }

    // Same numeric ordering as build.py's versionCode. No prereleases or alternate spellings.
    private static int number(String tag) {
        Matcher m = TAG.matcher(tag);
        if (!m.matches()) return -1;
        return Integer.parseInt(m.group(1)) * 10_000 + Integer.parseInt(m.group(2));
    }

    // Only the protocol's flat ASCII string fields are accepted. Reject duplicates,
    // escapes, extra JSON values and arbitrary server text before comparing URLs.
    private static final Pattern FIELD = Pattern.compile(
            "\"(version|android|android_unsigned|ios|url)\"\\s*:\\s*\"([a-zA-Z0-9.:/-]{0,160})\"");

    static MobileUpdate parse(String json, String current) {
        if (json.length() > MAX_BYTES || !json.matches("[\\x20-\\x7e\\r\\n\\t]*")) return UNAVAILABLE;
        String object = json.trim();
        if (!object.startsWith("{") || !object.endsWith("}")) return UNAVAILABLE;
        String body = object.substring(1, object.length() - 1).trim();
        if (body.isEmpty()) return EMPTY;
        Map<String, String> fields = new HashMap<>();
        for (String entry : body.split(",", -1)) {
            Matcher field = FIELD.matcher(entry.trim());
            if (!field.matches() || fields.put(field.group(1), field.group(2)) != null) return UNAVAILABLE;
        }
        boolean unsigned = !fields.containsKey("android") && fields.containsKey("android_unsigned");
        String version = fields.get(unsigned ? "android_unsigned" : "android");
        if (version == null || version.isEmpty()) return EMPTY; // e.g. iOS-only release
        if (number(current) < 0 || number(version) < 0 || !version.equals(fields.get("version"))
                || !(RELEASES + "tag/" + version).equals(fields.get("url"))) return UNAVAILABLE;
        if (number(version) <= number(current))
            return new MobileUpdate(null, "控制器提供 " + version + "，无需更新。", unsigned);
        return new MobileUpdate(version, "发现 Android 新版本 " + version + (unsigned ? "（未签名）" : ""), unsigned);
    }

    // Runs off the UI thread, independently of WebView sessions and the panel bundle probe.
    static MobileUpdate check(Controller controller) {
        HttpsURLConnection connection = null;
        try {
            URL url = new URL(controller.origin + "/api/v2/public/mobile");
            connection = (HttpsURLConnection) url.openConnection();
            connection.setRequestMethod("GET");
            connection.setRequestProperty("Accept", "application/json");
            connection.setRequestProperty("X-HopAxis-Platform", "android");
            connection.setRequestProperty("Accept-Encoding", "identity");
            connection.setInstanceFollowRedirects(false);
            connection.setUseCaches(false);
            connection.setConnectTimeout(3000);
            connection.setReadTimeout(3000);
            if (connection.getResponseCode() != 200) return UNAVAILABLE;
            String type = connection.getContentType();
            if (type == null || !"application/json".equalsIgnoreCase(type.split(";", 2)[0].trim())
                    || connection.getContentLengthLong() > MAX_BYTES) return UNAVAILABLE;
            try (InputStream in = connection.getInputStream()) {
                byte[] bytes = new byte[MAX_BYTES + 1];
                int used = 0;
                long start = System.nanoTime();
                while (used < bytes.length && System.nanoTime() - start < 3_000_000_000L
                        && !Thread.currentThread().isInterrupted()) {
                    int n = in.read(bytes, used, bytes.length - used);
                    if (n < 0) return parse(new String(bytes, 0, used, StandardCharsets.US_ASCII), AppVersion.TAG);
                    used += n;
                }
            }
        } catch (IOException | SecurityException ignored) {
            // An offline or legacy controller must never block login.
        } finally {
            if (connection != null) connection.disconnect();
        }
        return UNAVAILABLE;
    }
}
