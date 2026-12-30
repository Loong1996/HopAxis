package io.hopaxis.mobile;

import java.util.Locale;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

/** Parse the authority before any browser can reinterpret a numeric host or userinfo. */
final class Controller {
    private static final Pattern ROOT =
        Pattern.compile("(?i)https://([a-z0-9.-]{1,253})(?::([1-9][0-9]{0,4}))?/?");
    private static final Pattern LABEL =
        Pattern.compile("[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?");
    final String origin;

    final boolean portal;

    private Controller(String origin, boolean portal) {
        this.origin = origin;
        this.portal = portal;
    }

    Controller entry(boolean customer) { return new Controller(origin, customer); }
    String path() { return portal ? "/portal" : "/"; }

    static Controller parse(String text) {
        Matcher m = ROOT.matcher(text);
        if (!m.matches()) return null;
        String host = m.group(1).toLowerCase(Locale.ROOT);
        int port = m.group(2) == null ? 443 : Integer.parseInt(m.group(2));
        if (port > 65535) return null;
        String[] labels = host.split("\\.", -1);
        if (host.matches("[0-9.]+")) {
            if (labels.length != 4) return null;
            for (String s : labels) {
                if (!s.matches("0|[1-9][0-9]{0,2}") || Integer.parseInt(s) > 255) return null;
            }
        } else {
            for (String s : labels) if (!LABEL.matcher(s).matches()) return null;
            if (!labels[labels.length - 1].matches("[a-z].*")) return null;
        }
        return new Controller("https://" + host + (port == 443 ? "" : ":" + port), false);
    }

    boolean allows(String url, boolean mainFrame) {
        if (url == null || url.indexOf('\\') >= 0) return false;
        int slash = url.indexOf('/', "https://".length());
        if (slash < 0) slash = url.length();
        Controller other = parse(url.substring(0, slash));
        if (other == null || !origin.equals(other.origin)) return false;
        String rest = url.substring(slash);
        return !mainFrame || !portal && rest.isEmpty() || rest.equals(path()) || rest.startsWith(path() + "#");
    }
}
