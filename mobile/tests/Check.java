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
        assert c.allows("https://panel.lan:443/#routes", true);
        assert c.allows("https://panel.lan/api/v2/state", false);
        assert !c.allows("https://panel.lan/api/v2/state", true);
        for (String target : new String[]{"http://panel.lan/", "https://panel.lan.example/",
                "https://panel.lan:9810/", "https://panel.lan@evil/", "file:///etc/hosts",
                "content://panel.lan/", "blob:https://panel.lan/test", "data:text/html,123"}) {
            assert !c.allows(target, false) : target;
            assert !c.allows(target, true) : target;
        }
        Controller alternate = Controller.parse("https://PANEL.lan:9810/");
        assert alternate.allows("https://panel.lan:9810/#routes", true);
        assert !alternate.allows(c.origin + "/api/v2/state", false);
        assert !alternate.allows("https://panel.lan:9810/?token=secret", true);
        assert !alternate.allows("https://panel.lan:9810/\\evil", false);
        assert !alternate.allows(null, true);
        System.out.println("Android origin policy passed");
    }
}
