package io.hopaxis.mobile;

import java.util.Locale;

/** The only accepted WebView result is a small, same-origin palette hint. */
final class IconPalette {
    static String label(String zh, String en) {
        return Locale.getDefault().getLanguage().equals("zh") ? zh : en;
    }

    enum Icon {
        DEFAULT("MainActivity", label("冰川蓝（系统默认）", "Glacier (system default)")),
        TIDE("Tide", label("潮汐青", "Tide")),
        IRIS("Iris", label("鸢尾紫", "Iris")),
        COPPER("Copper", label("赤铜橙", "Copper")),
        GLACIER_NIGHT("GlacierNight", label("冰川蓝 · 深色", "Glacier · Dark")),
        TIDE_NIGHT("TideNight", label("潮汐青 · 深色", "Tide · Dark")),
        IRIS_NIGHT("IrisNight", label("鸢尾紫 · 深色", "Iris · Dark")),
        COPPER_NIGHT("CopperNight", label("赤铜橙 · 深色", "Copper · Dark"));

        final String alias, title;

        Icon(String component, String title) {
            this.alias = "io.hopaxis.mobile." + component;
            this.title = title;
        }
    }

    static String query(Controller site) {
        // Controller restricts the authority to ASCII labels, IPv4 and a port.
        return "(function(){if(location.origin!=='" + site.origin
                + "'||location.pathname!=='" + site.path() + "'||document.hidden)return null;"
                + "const r=document.documentElement,d=r.dataset.dark;"
                + "if(d!=='true'&&d!=='false')return null;"
                + "let c=r.dataset.brandColor;"
                + "if(c==='custom'){c=r.style.getPropertyValue(d==='true'?'--custom-dark':'--custom-light').trim();"
                + "if(!/^#[0-9a-f]{6}$/i.test(c))return null;}"
                + "else if(!['blue','teal','violet'].includes(c))return null;"
                + "return (d==='true'?'dark/':'light/')+c})()";
    }

    static Icon parse(String json) {
        if (json == null || json.length() < 4 || json.length() > 18
                || !json.startsWith("\"") || !json.endsWith("\"")) return null;
        switch (json.substring(1, json.length() - 1).toLowerCase(Locale.ROOT)) {
            case "light/blue": case "light/#0750aa": return Icon.DEFAULT;
            case "light/teal": case "light/#005c59": case "light/#006259": return Icon.TIDE;
            case "light/violet": case "light/#5f389e": case "light/#54329d": return Icon.IRIS;
            case "light/#913c17": return Icon.COPPER;
            case "dark/blue": case "dark/#9ccaff": return Icon.GLACIER_NIGHT;
            case "dark/teal": case "dark/#57d2c6": return Icon.TIDE_NIGHT;
            case "dark/violet": case "dark/#c1a7ff": return Icon.IRIS_NIGHT;
            case "dark/#ffc2a0": return Icon.COPPER_NIGHT;
            default: return null;
        }
    }

    private Icon candidate;
    private long lastChange = -1;

    void reset() { candidate = null; }

    Icon next(String json, Icon current, long now) {
        Icon icon = parse(json);
        if (icon == null || current == icon) {
            reset();
            return null;
        }
        if (candidate != icon) {
            candidate = icon;
            return null;
        }
        if (lastChange >= 0 && now - lastChange < 6000) return null;
        lastChange = now;
        reset();
        return icon;
    }
}
