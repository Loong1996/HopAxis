package io.hopaxis.mobile;

import java.text.DateFormat;
import java.util.Date;
import java.util.Locale;

/** A summary is never stored. Enabling alerts binds them to one authenticated browser session. */
final class Subscription {
    static final long WEEK = 7 * 86400L;
    final String session;
    final long now, active, expires, remaining, quota;
    final boolean incomplete;

    private Subscription(String[] f) {
        session = f[0];
        now = Long.parseLong(f[1]);
        active = Long.parseLong(f[2]);
        expires = Long.parseLong(f[3]);
        remaining = Long.parseLong(f[4]);
        quota = Long.parseLong(f[5]);
        incomplete = f[6].equals("1");
    }

    static Subscription parse(String text) {
        if (text == null || text.length() > 128 || !text.matches("[0-9a-f]{32}(?::(?:0|[1-9][0-9]{0,15})){5}:[01]")) return null;
        Subscription s = new Subscription(text.split(":"));
        if (s.now < 1 || s.now >= 253402300800L || s.expires >= 253402300800L
                || s.remaining > s.quota || s.quota > 9007199254740991L || s.active > 1000000
                || (s.active == 0 ? s.expires != 0 || s.quota != 0 : s.expires <= s.now)) return null;
        return s;
    }

    long expiryDelay() { return Math.max(1, expires - now - WEEK); }
    boolean low() { return quota > 0 && remaining * 5 <= quota; }

    private static String bytes(long n) {
        int unit = 0;
        double value = n;
        while (value >= 1024) { unit++; value /= 1024; }
        return String.format(Locale.ROOT, "%.1f %s", value, new String[]{"B","KiB","MiB","GiB","TiB","PiB"}[unit]);
    }

    String summary() {
        if (active == 0) return "当前没有有效订阅。";
        String date = DateFormat.getDateTimeInstance(DateFormat.MEDIUM, DateFormat.SHORT).format(new Date(expires * 1000));
        return "有效订阅 " + active + " 份 · 最近到期 " + date
                + (quota > 0 ? "\n余量比例最低的额度 " + bytes(remaining) + " / " + bytes(quota)
                        + String.format(Locale.ROOT, "（%.1f%%）", 100.0 * remaining / quota)
                        : "\n暂无可确认的流量额度。")
                + (incomplete ? "\n部分额度未确认，请在门户核对。" : "");
    }

    static final class Monitor {
        final String session;
        long expiry;
        boolean low;
        Monitor(Subscription s) { session = s.session; }
        boolean accepts(Subscription s) { return session.equals(s.session); }
        boolean changedTraffic(Subscription s) {
            if (!accepts(s) || s.incomplete && !s.low() || s.low() == low) return false;
            low = s.low();
            return true;
        }
    }
}
