package io.hopaxis.mobile;

import java.io.ByteArrayInputStream;
import java.io.IOException;
import java.io.InputStream;
import java.net.URL;
import java.net.URLConnection;
import java.net.URLStreamHandler;
import java.nio.charset.StandardCharsets;
import java.security.cert.Certificate;
import java.util.Arrays;
import javax.net.ssl.HttpsURLConnection;

public final class AndroidUpdates {
    private static final String RELEASES = "https://github.com/Loong1996/HopAxis/releases/";
    private static final String NEW = "v2.10.1";
    private static final String TAG = RELEASES + "tag/" + NEW;
    private static final String JSON = "{ \"url\": \"" + TAG + "\",\"version\":\"" + NEW
            + "\", \"ios\":\"" + NEW + "\",\"android\":\"" + NEW + "\" }\n";
    private static int status = 200;
    private static String type = "application/json; charset=utf-8";
    private static byte[] content = JSON.getBytes(StandardCharsets.US_ASCII);
    private static long length = -1;
    private static boolean read, closed;

    private static final class Mock extends HttpsURLConnection {
        Mock(URL url) { super(url); }
        public void connect() {}
        public void disconnect() { closed = true; }
        public boolean usingProxy() { return false; }
        public String getCipherSuite() { throw new AssertionError(); }
        public Certificate[] getLocalCertificates() { throw new AssertionError(); }
        public Certificate[] getServerCertificates() { throw new AssertionError(); }
        @Override public int getResponseCode() throws IOException {
            assert url.toString().equals("https://panel.lan:9810/api/v2/public/mobile");
            assert "GET".equals(getRequestMethod());
            assert "android".equals(getRequestProperty("X-HopAxis-Platform"));
            assert "application/json".equals(getRequestProperty("Accept"));
            assert !getUseCaches() && !getInstanceFollowRedirects();
            assert getConnectTimeout() > 0 && getReadTimeout() > 0;
            assert getRequestProperty("Cookie") == null && getRequestProperty("Authorization") == null;
            if (status == 0) throw new IOException("offline");
            return status;
        }
        @Override public String getContentType() { return type; }
        @Override public long getContentLengthLong() { return length; }
        @Override public InputStream getInputStream() {
            read = true;
            return new ByteArrayInputStream(content);
        }
    }

    private static void reject(String text) {
        MobileUpdate result = MobileUpdate.parse(text, "v2.1.0");
        assert result.available == null : text;
        assert result.releasePage().equals(RELEASES + "latest");
    }

    private static MobileUpdate fetch(boolean shouldRead) {
        read = closed = false;
        MobileUpdate result = MobileUpdate.check(Controller.parse("https://panel.lan:9810"));
        assert closed && read == shouldRead;
        return result;
    }

    public static void main(String[] args) {
        URL.setURLStreamHandlerFactory(protocol -> new URLStreamHandler() {
            @Override protected URLConnection openConnection(URL url) {
                assert protocol.equals("https");
                return new Mock(url);
            }
        });
        MobileUpdate newer = MobileUpdate.parse(JSON, "v2.9.9999");
        assert NEW.equals(newer.available) && TAG.equals(newer.releasePage());
        String androidOnly = "{\"android\":\"" + NEW + "\",\"url\":\"" + TAG + "\",\"version\":\"" + NEW + "\"}\n";
        assert TAG.equals(MobileUpdate.parse(androidOnly, "v2.9.0").releasePage());
        reject(androidOnly.replace("\"android\"", "\"ios\""));
        String preview = androidOnly.replace("\"android\"", "\"android_unsigned\"");
        MobileUpdate unsigned = MobileUpdate.parse(preview, "v2.9.9");
        assert unsigned.unsigned && NEW.equals(unsigned.available) && unsigned.message.contains("未签名");
        reject(preview.replace("\"android_unsigned\":\"" + NEW, "\"android_unsigned\":\"v2.2.3"));
        assert !newer.unsigned;
        assert MobileUpdate.parse(JSON, NEW).available == null;
        assert MobileUpdate.parse(JSON, "v2.10.2").available == null;
        assert MobileUpdate.parse(JSON, "1.0").available == null;
        assert "v2.1.10".equals(MobileUpdate.parse(JSON.replace(NEW, "v2.1.10"), "v2.1.9").available);
        for (String bad : new String[]{"", "v2.01.2", "2.1.3", "v2.9.3-rc1", "v2.2.10000",
                "v2.3.+2", "v3.0.0", "v2.9999999999999999.0", "v2.1.2/..", "v2.1.2\n", "v2.3.4?x"})
            reject(JSON.replace(NEW, bad));
        for (String url : new String[]{"http://github.com/Loong1996/HopAxis/releases/tag/" + NEW,
                "https://github.com.evil/tag/" + NEW, "https://github.com@evil/", "intent://installer/",
                TAG + "?next=x", TAG + "#asset", TAG + "/", TAG + ".apk", TAG.replace(NEW, "v2.10.2"),
                TAG.replace("Loong1996", "Other"), TAG.replace("/tag/", "/download/")})
            reject(JSON.replace(TAG, url));
        for (String broken : new String[]{"", "{}", "  {  }\r\n", "null", "[]", "<html>", JSON + "{}",
                JSON.replace("}", ",}"), JSON.replace("}", ",\"android\":\"" + NEW + "\"}"),
                JSON.replace("\"android\"", "\"wrong\""), JSON.replace("\"version\"", "\"wrong\""),
                JSON.replace("\"url\"", "\"wrong\""), JSON.replace("{", "{\0"), JSON.replace("\"ios\"", "\"url\""),
                JSON.replace("\"android\":\"" + NEW, "\"android\":\"v2.2.3")})
            reject(broken);
        MobileUpdate response = fetch(true);
        assert response.message.equals(MobileUpdate.parse(JSON, AppVersion.TAG).message);
        for (int code : new int[]{0, 204, 301, 302, 307, 400, 401, 403, 404, 500}) {
            status = code;
            assert fetch(false).available == null;
        }
        status = 200;
        for (String mime : new String[]{null, "text/html", "application/jsonp"}) {
            type = mime;
            assert fetch(false).available == null;
        }
        type = "application/json";
        length = 4097;
        assert fetch(false).available == null;
        length = -1;
        byte[] padded = new byte[4097];
        Arrays.fill(padded, (byte) ' ');
        System.arraycopy(content, 0, padded, 0, content.length);
        content = padded;
        assert fetch(true).available == null;
        content = "{}".getBytes(StandardCharsets.US_ASCII);
        assert fetch(true).available == null;
        System.out.println("Android numeric version, trusted release URL, legacy and bounded HTTPS mocks passed");
    }
}
