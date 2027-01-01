package io.hopaxis.mobile;

import java.security.KeyStore;
import java.security.cert.CertificateFactory;
import javax.net.ssl.HttpsURLConnection;
import javax.net.ssl.SSLContext;
import javax.net.ssl.TrustManagerFactory;

/** One local JVM, the real Android HEAD probe, and the test controller's CA only. */
public final class ConsoleRoot {
    public static void main(String[] args) throws Exception {
        Controller controller = Controller.parse(args[0]);
        if (controller == null || !controller.origin.startsWith("https://127.0.0.1:")) {
            throw new IllegalArgumentException("expected a private test origin");
        }
        KeyStore trusted = KeyStore.getInstance(KeyStore.getDefaultType());
        trusted.load(null);
        trusted.setCertificateEntry("fixture", CertificateFactory.getInstance("X.509").generateCertificate(System.in));
        TrustManagerFactory trust = TrustManagerFactory.getInstance(TrustManagerFactory.getDefaultAlgorithm());
        trust.init(trusted);
        SSLContext tls = SSLContext.getInstance("TLS");
        tls.init(null, trust.getTrustManagers(), null);
        HttpsURLConnection.setDefaultSSLSocketFactory(tls.getSocketFactory());

        PanelBundle bundle = new PanelBundle(controller);
        boolean local = args[1].equals("local");
        if (bundle.probe() != local) throw new AssertionError("incorrect native resource choice");
        String main = bundle.route(controller.origin + "/admin", "GET", true);
        if (local ? !"index.html".equals(main) : main != null) throw new AssertionError("incorrect console route");
        if (bundle.route(controller.origin + "/api/v2/state", "GET", false) != null) {
            throw new AssertionError("the API must stay on the network");
        }
        System.out.println("PASS Android HEAD, " + (local ? "bundled assets" : "HTTPS fallback"));
    }
}
