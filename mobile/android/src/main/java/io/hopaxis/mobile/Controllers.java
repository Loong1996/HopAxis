package io.hopaxis.mobile;

import java.util.Collections;
import java.util.Map;
import java.util.TreeMap;
import java.util.function.Consumer;

/** Private preferences contain validated origins, display names and the selected role. */
final class Controllers {
    private static final String PREFIX = "favorite:";
    private final Map<String, String> names = new TreeMap<>();
    private Controller current;
    private int generation;
    private boolean preferPortal;

    Controllers(Map<String, ?> saved) {
        for (Map.Entry<String, ?> entry : saved.entrySet()) {
            if (!entry.getKey().startsWith(PREFIX) || !(entry.getValue() instanceof String)) continue;
            Controller c = Controller.parse(entry.getKey().substring(PREFIX.length()));
            String name = (String) entry.getValue();
            if (c != null && validName(name)) save(c, name);
        }
        // Migrate the original single-controller preference on first launch.
        Object last = saved.get("origin");
        if (last instanceof String) current = Controller.parse((String) last);
        // Older favorites without an entry were administrator connections.
        preferPortal = "portal".equals(saved.get("entry")) || (current == null && names.isEmpty());
        if (current != null) {
            current = current.entry(preferPortal);
            names.putIfAbsent(current.origin, "");
        }
    }

    static boolean validName(String name) {
        return name.codePointCount(0, name.length()) <= 32
                && !name.matches("(?s).*[\\p{Cc}\\p{Cf}\\p{Cs}\\p{Zl}\\p{Zp}].*");
    }

    void save(Controller c, String name) {
        if (!validName(name)) throw new IllegalArgumentException("Invalid controller name");
        names.put(c.origin, name.trim());
    }

    void forget(Controller c) {
        names.remove(c.origin);
        if (names.isEmpty()) preferPortal = true;
        if (current != null && c.origin.equals(current.origin)) disconnect();
    }

    void select(Controller c) {
        invalidate();
        if (!names.containsKey(c.origin)) throw new IllegalArgumentException("Unknown controller");
        current = c;
        preferPortal = c.portal;
    }

    // A switch, failure or destroyed Activity invalidates outstanding WebView callbacks.
    void invalidate() { generation++; }

    void afterCookieRemoval(Consumer<Runnable> removeCookies, Runnable open) {
        if (current == null) throw new IllegalStateException("No selected controller");
        int ticket = generation;
        removeCookies.accept(() -> {
            if (ticket == generation) open.run();
        });
    }

    void disconnect() {
        invalidate();
        current = null;
    }

    Controller current() { return current; }
    boolean preferPortal() { return preferPortal; }
    Map<String, String> favorites() { return Collections.unmodifiableMap(names); }

    Map<String, String> preferences() {
        Map<String, String> result = new TreeMap<>();
        if (current != null) result.put("origin", current.origin);
        if (preferPortal && !names.isEmpty()) result.put("entry", "portal");
        for (Map.Entry<String, String> entry : names.entrySet())
            result.put(PREFIX + entry.getKey(), entry.getValue());
        return result;
    }
}
