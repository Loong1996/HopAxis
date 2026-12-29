import com.android.apksig.ApkVerifier;

import java.io.File;
import java.security.MessageDigest;
import java.util.HexFormat;

/** Host-only verification against an independently recorded release certificate. */
public final class ReleaseCheck {
    public static void main(String[] args) throws Exception {
        if (args.length != 2 || !args[1].matches("[a-fA-F0-9]{64}"))
            throw new IllegalArgumentException("Expected APK and 64 hexadecimal SHA-256 certificate digits");
        var result = new ApkVerifier.Builder(new File(args[0])).setMinCheckedPlatformVersion(24).build().verify();
        if (!result.isVerified() || !result.isVerifiedUsingV2Scheme() ||
                !result.isVerifiedUsingV3Scheme() || result.getSignerCertificates().size() != 1)
            throw new SecurityException("Invalid APK signature: " + result.getAllErrors());
        var cert = result.getSignerCertificates().get(0);
        cert.checkValidity();
        var sha = HexFormat.of().formatHex(MessageDigest.getInstance("SHA-256").digest(cert.getEncoded()));
        if (!sha.equalsIgnoreCase(args[1]))
            throw new SecurityException("Unexpected signing certificate");
        System.out.println("Verified v2 + v3 certificate SHA-256 " + sha);
    }
}
