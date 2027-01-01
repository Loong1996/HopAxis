package io.hopaxis.mobile;

import java.nio.file.Files;
import java.nio.file.Paths;

public class Check {
    public static void main(String[] args) throws Exception {
        for (String line : Files.readAllLines(Paths.get(args[0]))) {
            if (line.startsWith("#")) continue;
            String[] test = line.split("\t");
            Controller parsed = Controller.parse(test[0]);
            if (!(parsed == null ? "-" : parsed.origin).equals(test[1])) throw new AssertionError(line);
        }
        Controller c = Controller.parse("https://panel.lan");
        assert c.allows("https://panel.lan:443/admin#routes", true);
        for (String bad : new String[]{"", "/", "/#routes", "/admin/", "/admin?token=x", "/%61dmin", "/admin/test"})
            assert !c.allows(c.origin + bad, true) : bad;
        assert c.allows("https://panel.lan/api/v2/state", false);
        assert !c.allows("https://panel.lan/api/v2/state", true);
        for (String target : new String[]{"http://panel.lan/", "https://panel.lan.example/",
                "https://panel.lan:9810/", "https://panel.lan@evil/", "file:///etc/hosts",
                "content://panel.lan/", "blob:https://panel.lan/test", "data:text/html,123"}) {
            assert !c.allows(target, false) : target;
            assert !c.allows(target, true) : target;
        }
        Controller alternate = Controller.parse("https://PANEL.lan:9810/");
        assert alternate.allows("https://panel.lan:9810/admin#routes", true);
        assert !alternate.allows(c.origin + "/api/v2/state", false);
        assert !alternate.allows("https://panel.lan:9810/?token=secret", true);
        assert !alternate.allows("https://panel.lan:9810/\\evil", false);
        assert !alternate.allows(null, true);
        Controller portal = alternate.entry(true);
        assert portal.allows(portal.origin + "/portal#subs", true);
        assert !alternate.allows(portal.origin + "/portal", true);
        for (String bad : new String[]{"/", "/admin", "/portal/", "/portal?token=x", "/portal/pay", "/%70ortal", "/api/v2/state"})
            assert !portal.allows(portal.origin + bad, true);
        assert !portal.allows(c.origin + "/portal", true);
        String session = "0123456789abcdef0123456789abcdef";
        Subscription low = Subscription.parse(session + ":100:2:604910:20:100:0");
        assert low != null && low.low() && low.expiryDelay() == 10 && low.summary().contains("20.0%");
        Subscription.Monitor monitor = new Subscription.Monitor(low);
        assert monitor.changedTraffic(low) && !monitor.changedTraffic(low);
        assert !monitor.changedTraffic(Subscription.parse(session + ":101:2:604910:0:0:1"));
        assert !monitor.changedTraffic(Subscription.parse("a" + session.substring(1) + ":100:2:604910:50:100:0"));
        assert monitor.changedTraffic(Subscription.parse(session + ":101:2:604910:21:100:0"));
        assert monitor.changedTraffic(low);
        assert Subscription.parse(session + ":100:1:200:0:0:0").expiryDelay() == 1;
        assert Subscription.parse(session + ":100:0:0:0:0:0").summary().contains("没有有效订阅");
        for (String bad : new String[]{"", "0:1:0:0:0:0", "10:1:10:5:10:0", "10:1:20:20:19:0",
                "10:1:20:0:9007199254740992:0", "10:0:20:0:0:0", "10:1:20:0:0:2", "10:1:20:0:0:0:evil"})
            assert Subscription.parse(session + ":" + bad) == null;
        System.out.println("Android origin, portal, session, traffic crossing, unknown quota and reminder bounds passed");
    }
}
