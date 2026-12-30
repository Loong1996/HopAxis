package io.hopaxis.mobile;

import io.hopaxis.mobile.IconPalette.Icon;
import java.util.HashSet;

public final class AndroidIcons {
    public static void main(String[] args) {
        String[] hints = {"light/blue", "light/teal", "light/violet", "light/#913c17",
                          "dark/blue", "dark/teal", "dark/violet", "dark/#ffc2a0"};
        HashSet<String> names = new HashSet<>();
        for (Icon icon : Icon.values()) {
            assert names.add(icon.alias);
            assert IconPalette.parse("\"" + hints[icon.ordinal()] + "\"") == icon;
        }
        assert names.size() == 8;
        assert IconPalette.parse("\"light/#006259\"") == Icon.TIDE;
        assert IconPalette.parse("\"dark/#C1A7FF\"") == Icon.IRIS_NIGHT;
        assert IconPalette.parse("\"dark/#9ccaff\"") == Icon.GLACIER_NIGHT;
        for (String bad : new String[]{null, "", "blue", "null", "23", "{}", "\"light/#123456\"",
                "\"dark/http://test\"", "\"light/file:x\"", "\"io.hopaxis.mobile.Tide\"", "\"light/blue\\n\""})
            assert IconPalette.parse(bad) == null;
        IconPalette state = new IconPalette();
        String next = "\"dark/teal\"";
        assert state.next(next, Icon.DEFAULT, 0) == null;
        assert state.next(next, Icon.DEFAULT, 1300) == Icon.TIDE_NIGHT;
        assert state.next(next, Icon.TIDE_NIGHT, 2600) == null;
        String back = "\"light/blue\"";
        assert state.next(back, Icon.TIDE_NIGHT, 4000) == null;
        assert state.next(back, Icon.TIDE_NIGHT, 5300) == null;
        state.reset();
        assert state.next(back, Icon.TIDE_NIGHT, 8500) == null;
        assert state.next(back, Icon.TIDE_NIGHT, 9800) == Icon.DEFAULT;
        String query = IconPalette.query(Controller.parse("https://127.0.0.1:9443"));
        assert query.contains("location.origin!=='https://127.0.0.1:9443'") && query.contains("document.hidden");
        assert !query.contains("fetch(") && !query.contains("cookie") && !query.contains("localStorage");
        System.out.println("Android icon palettes, fallback, debouncing and same-origin query passed");
    }
}
