package io.hopaxis.mobile;

import android.content.ComponentName;
import android.content.Context;
import android.content.SharedPreferences;
import android.content.pm.PackageManager;
import android.os.Build;
import java.util.ArrayList;
import java.util.EnumSet;
import java.util.List;
import io.hopaxis.mobile.IconPalette.Icon;

/** One launchable activity alias for the whole installation, across favorites.
 * No shortcut creation, downloaded icons, device policy change or new permission.
 */
final class LauncherIcons {
    private final PackageManager manager;
    private final SharedPreferences settings;
    private final String appId;
    private boolean supported = true;

    LauncherIcons(Context context) {
        manager = context.getPackageManager();
        appId = context.getPackageName();
        settings = context.getSharedPreferences("launcher", Context.MODE_PRIVATE);
        if (!settings.contains("follow")) {
            // Do not change the icon on upgrades from an existing installation.
            follow(context.getSharedPreferences("controller", Context.MODE_PRIVATE).getAll().isEmpty());
        }
        try {
            String pending = settings.getString("transition", null);
            Icon recover = pending == null ? Icon.DEFAULT : Icon.valueOf(pending);
            if (pending != null || enabled().size() != 1) {
                set(recover);
                settings.edit().remove("transition").apply();
            }
        } catch (RuntimeException unavailable) {
            supported = false;
            settings.edit().putBoolean("follow", false).apply();
        }
    }

    boolean supported() { return supported; }
    boolean following() { return supported && settings.getBoolean("follow", false); }
    void follow(boolean on) { settings.edit().putBoolean("follow", on && supported).apply(); }

    Icon current() {
        try {
            EnumSet<Icon> enabled = enabled();
            if (enabled.size() == 1) return enabled.iterator().next();
        } catch (RuntimeException unavailable) {
            supported = false;
        }
        return null;
    }

    private ComponentName component(Icon i) { return new ComponentName(appId, i.alias); }

    private EnumSet<Icon> enabled() {
        EnumSet<Icon> active = EnumSet.noneOf(Icon.class);
        for (Icon icon : Icon.values()) {
            int state = manager.getComponentEnabledSetting(component(icon));
            if (state == PackageManager.COMPONENT_ENABLED_STATE_ENABLED ||
                    state == PackageManager.COMPONENT_ENABLED_STATE_DEFAULT && icon == Icon.DEFAULT)
                active.add(icon);
            else if (state != PackageManager.COMPONENT_ENABLED_STATE_DEFAULT &&
                    state != PackageManager.COMPONENT_ENABLED_STATE_DISABLED)
                throw new IllegalStateException("Launcher settings unavailable");
        }
        return active;
    }

    boolean select(Icon target) {
        if (!supported || target == null) return false;
        Icon prior = current();
        if (prior == target) return true;
        if (!supported || !settings.edit().putString("transition", target.name()).commit()) return false;
        try {
            set(target);
            settings.edit().remove("transition").apply();
            return true;
        } catch (RuntimeException failure) {
            try {
                set(prior == null ? Icon.DEFAULT : prior);
                settings.edit().remove("transition").apply();
            } catch (RuntimeException unavailable) {
                // A later launch can finish the persisted transition.
                supported = false;
            }
            return false;
        }
    }

    private void set(Icon target) {
        EnumSet<Icon> active = enabled();
        if (active.equals(EnumSet.of(target))) return;
        if (Build.VERSION.SDK_INT >= 33) {
            Api33.replace(manager, appId, target);
        } else {
            // Old launchers do not support an atomic update. Make the new
            // launch action available before retiring the previous action.
            if (!active.contains(target)) manager.setComponentEnabledSetting(component(target),
                PackageManager.COMPONENT_ENABLED_STATE_ENABLED, PackageManager.DONT_KILL_APP);
            for (Icon icon : active) if (icon != target)
                manager.setComponentEnabledSetting(component(icon),
                    PackageManager.COMPONENT_ENABLED_STATE_DISABLED, PackageManager.DONT_KILL_APP);
        }
        if (!enabled().equals(EnumSet.of(target))) throw new IllegalStateException("Launcher update incomplete");
    }

    private static class Api33 {
        static void replace(PackageManager manager, String appId, Icon target) {
            List<PackageManager.ComponentEnabledSetting> changes = new ArrayList<>();
            for (Icon icon : Icon.values()) {
                changes.add(new PackageManager.ComponentEnabledSetting(new ComponentName(appId, icon.alias),
                    icon == target ? PackageManager.COMPONENT_ENABLED_STATE_ENABLED
                                   : PackageManager.COMPONENT_ENABLED_STATE_DISABLED, PackageManager.DONT_KILL_APP));
            }
            manager.setComponentEnabledSettings(changes);
        }
    }
}
