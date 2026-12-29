import com.android.apksig.ApkSigner;
import com.android.apksig.ApkVerifier;
import com.android.apksig.KeyConfig;

import java.io.File;
import java.security.KeyStore;
import java.security.MessageDigest;
import java.security.PrivateKey;
import java.security.cert.X509Certificate;
import java.util.List;
import java.util.HexFormat;
import javax.security.auth.x500.X500Principal;

/** Host-only helper. Only the newly generated PKCS12 stream enters this process. */
public final class DebugApk {
    public static void main(String[] args) throws Exception {
        File apk = new File(args[0]);
        X509Certificate created = null;
        if (args.length == 2) {
            char[] password = System.getenv("HOPAXIS_TEMP_PASSWORD").toCharArray();
            KeyStore store = KeyStore.getInstance("PKCS12");
            store.load(System.in, password);
            created = (X509Certificate) store.getCertificate("hopaxis-local");
            PrivateKey key = (PrivateKey) store.getKey("hopaxis-local", password);
            var signer = new ApkSigner.SignerConfig.Builder("HOPAXIS", new KeyConfig.Jca(key), List.of(created)).build();
            new ApkSigner.Builder(List.of(signer)).setInputApk(new File(args[1])).setOutputApk(apk)
                    .setV1SigningEnabled(false).setV2SigningEnabled(true)
                    .setV3SigningEnabled(true).setV4SigningEnabled(false).build().sign();
        }
        // Check v2 independently of Android 9+'s preference for v3.
        var result = new ApkVerifier.Builder(apk).setMinCheckedPlatformVersion(24).build().verify();
        if (!result.isVerified() || !result.isVerifiedUsingV2Scheme()
                || !result.isVerifiedUsingV3Scheme() || result.getSignerCertificates().size() != 1)
            throw new SecurityException("Invalid APK signature: " + result.getAllErrors());
        X509Certificate signer = result.getSignerCertificates().get(0);
        signer.checkValidity();
        if (!signer.getSubjectX500Principal().equals(new X500Principal("CN=HopAxis Local Debug"))
                || (created != null && !created.equals(signer)))
            throw new SecurityException("Unexpected local signer");
        System.out.println("Verified APK v2 + v3, " + signer.getSubjectX500Principal());
        System.out.println("Test certificate SHA-256 " +
                HexFormat.of().formatHex(MessageDigest.getInstance("SHA-256").digest(signer.getEncoded())));
    }
}
