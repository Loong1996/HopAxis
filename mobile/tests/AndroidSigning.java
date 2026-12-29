import com.android.apksig.ApkSigner;
import com.android.apksig.KeyConfig;
import java.io.File;
import java.security.KeyStore;
import java.security.MessageDigest;
import java.security.PrivateKey;
import java.security.cert.X509Certificate;
import java.util.HexFormat;
import java.util.List;

/** Model an external signer using a fresh test identity on stdin, never a release credential. */
public final class AndroidSigning {
    public static void main(String[] args) throws Exception {
        char[] password = System.getenv("HOPAXIS_TEST_PASSWORD").toCharArray();
        KeyStore store = KeyStore.getInstance("PKCS12");
        store.load(System.in, password);
        X509Certificate cert = (X509Certificate) store.getCertificate("fixture");
        PrivateKey key = (PrivateKey) store.getKey("fixture", password);
        var signer = new ApkSigner.SignerConfig.Builder("FIXTURE", new KeyConfig.Jca(key), List.of(cert)).build();
        for (int i = 0; i < args.length; i += 2) {
            new ApkSigner.Builder(List.of(signer))
                    .setInputApk(new File(args[i])).setOutputApk(new File(args[i + 1]))
                    .setV1SigningEnabled(false).setV2SigningEnabled(true)
                    .setV3SigningEnabled(true).setV4SigningEnabled(false).build().sign();
        }
        System.out.println(HexFormat.of().formatHex(MessageDigest.getInstance("SHA-256").digest(cert.getEncoded())));
    }
}
