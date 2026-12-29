package io.hopaxis.mobile;

/** Only the enabled flag is persisted. A restored activity always starts locked if enabled. */
final class DeviceLock {
    enum Action { ENABLE, DISABLE, UNLOCK }
    private boolean enabled;
    private boolean locked;
    private Action pending;

    DeviceLock(boolean enabled) { this.enabled = locked = enabled; }
    boolean enabled() { return enabled; }
    boolean locked() { return locked; }
    void background() { locked = enabled; }

    boolean begin(Action action, boolean secure) {
        if (!secure || pending != null) return false;
        if (action != (locked ? Action.UNLOCK : enabled ? Action.DISABLE : Action.ENABLE)) return false;
        pending = action;
        return true;
    }

    interface Save { boolean set(boolean enabled); }

    boolean finish(boolean verified, Save save) {
        Action action = pending;
        pending = null;
        if (!verified || action == null) return false;
        if (action != Action.UNLOCK) {
            boolean value = action == Action.ENABLE;
            if (!save.set(value)) return false;
            enabled = value;
        }
        locked = false;
        return true;
    }
}
