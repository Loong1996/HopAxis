import com.android.apksig.ApkVerifier;
import com.android.apksig.apk.ApkUtils;
import com.android.apksig.util.DataSources;

import java.io.File;
import java.io.RandomAccessFile;
import java.security.MessageDigest;
import java.util.HexFormat;
import javax.security.auth.x500.X500Principal;

/** Host-only verification against an independently recorded release certificate. */
public final class ReleaseCheck {
    public static void main(String[] args) throws Exception {
        if (args.length != 2 || !args[1].matches("[a-fA-F0-9]{64}"))
            throw new IllegalArgumentException("Expected APK and 64 hexadecimal SHA-256 certificate digits");
        var result = new ApkVerifier.Builder(new File(args[0])).setMinCheckedPlatformVersion(24).build().verify();
        if (!result.isVerified() || !result.isVerifiedUsingV2Scheme() ||
                !result.isVerifiedUsingV3Scheme() || result.getSignerCertificates().size() != 1 ||
                result.getV2SchemeSigners().size() != 1 || result.getV3SchemeSigners().size() != 1 ||
                !result.getV31SchemeSigners().isEmpty())
            throw new SecurityException("Invalid APK signature: " + result.getAllErrors());
        var cert = result.getSignerCertificates().get(0);
        cert.checkValidity();
        var sha = HexFormat.of().formatHex(MessageDigest.getInstance("SHA-256").digest(cert.getEncoded()));
        if (!sha.equalsIgnoreCase(args[1]) ||
                !cert.equals(result.getV2SchemeSigners().get(0).getCertificate()) ||
                !cert.equals(result.getV3SchemeSigners().get(0).getCertificate()))
            throw new SecurityException("Unexpected signing certificate");
        if (cert.getSubjectX500Principal().equals(new X500Principal("CN=HopAxis Local Debug")))
            throw new SecurityException("Development certificate forbidden for release");
        try (var file = new RandomAccessFile(args[0], "r")) {
            var manifest = ApkUtils.getAndroidManifest(DataSources.asDataSource(file));
            if (!"io.hopaxis.mobile".equals(ApkUtils.getPackageNameFromBinaryAndroidManifest(manifest.duplicate()))
                    || ApkUtils.getDebuggableFromBinaryAndroidManifest(manifest.duplicate()))
                throw new SecurityException("Expected non-debuggable HopAxis release package");
        }
        System.out.println("Verified v2 + v3 certificate SHA-256 " + sha);
    }
}
