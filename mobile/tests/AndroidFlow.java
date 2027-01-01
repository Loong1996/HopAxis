package io.hopaxis.mobile;

import android.webkit.WebViewClient;
import java.text.SimpleDateFormat;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.Map;
import java.util.Locale;
import java.util.TimeZone;

public class AndroidFlow {
    public static void main(String[] args) {
        Map<String, Object> prefs = new HashMap<>();
        assert new Controllers(prefs).preferPortal();
        prefs.put("origin", "HTTPS://PANEL.LAN:443/");
        prefs.put("favorite:http://other.lan", "HTTP");
        prefs.put("favorite:https://panel.lan/?token=x", "Invalid");
        prefs.put("favorite:https://other.lan", 1);
        prefs.put("favorite:https://test.lan", "bad\nname");
        prefs.put("password", "discard");
        Controllers list = new Controllers(prefs);
        Controller a = list.current();
        Controller b = Controller.parse("https://panel.lan:9810");
        assert a.origin.equals("https://panel.lan");
        assert list.favorites().size() == 1;
        assert list.preferences().size() == 2;
        assert !list.preferences().containsKey("password");
        list.save(a, "华东");
        list.save(Controller.parse("https://PANEL.lan:443/"), " 主站 ");
        list.save(b, "测试");
        assert "主站".equals(list.favorites().get(a.origin));
        assert list.favorites().size() == 2;
        ArrayList<Runnable> pending = new ArrayList<>();
        ArrayList<String> opened = new ArrayList<>();
        list.afterCookieRemoval(pending::add, () -> opened.add(a.origin));
        assert opened.isEmpty();
        list.disconnect();
        list.select(b);
        list.afterCookieRemoval(pending::add, () -> opened.add(b.origin));
        pending.get(0).run(); // the old controller's cleanup finished late
        assert opened.isEmpty();
        pending.get(1).run();
        assert opened.size() == 1 && opened.get(0).equals(b.origin);
        list.afterCookieRemoval(pending::add, () -> opened.add("stale"));
        list.disconnect();
        list.select(b); // same origin again, but a different session
        pending.get(2).run();
        assert opened.size() == 1;
        list.disconnect();
        list = new Controllers(list.preferences());
        assert list.current() == null;
        list.select(b);
        assert !list.current().allows(a.origin + "/", true);
        list.disconnect(); // connection failed
        assert !list.preferences().containsKey("origin");
        list.select(b); // manual retry
        list = new Controllers(list.preferences());
        assert list.current().origin.equals(b.origin);
        assert list.favorites().get(b.origin).equals("测试");
        list.forget(b);
        assert list.current() == null && list.favorites().size() == 1;
        try {
            list.select(b);
            throw new AssertionError("Forgotten controller selected");
        } catch (IllegalArgumentException expected) {}
        list.select(a.entry(true));
        assert new Controllers(list.preferences()).current().portal;
        list.disconnect();
        assert list.preferPortal() && new Controllers(list.preferences()).preferPortal();
        list.select(a);
        assert !new Controllers(list.preferences()).current().portal;
        list.disconnect();
        assert !list.preferPortal() && !new Controllers(list.preferences()).preferPortal();
        list.forget(a);
        assert list.preferPortal() && list.preferences().isEmpty();
        assert Controllers.validName("🗺 控制器 01");
        assert !Controllers.validName("abc\u202etest");
        assert !Controllers.validName("123456789012345678901234567890123");
        assert ConnectionError.network(WebViewClient.ERROR_HOST_LOOKUP).contains("离线");
        assert ConnectionError.network(WebViewClient.ERROR_TIMEOUT).contains("超时");
        assert ConnectionError.network(WebViewClient.ERROR_FAILED_SSL_HANDSHAKE).contains("证书");
        assert ConnectionError.http(403).contains("权限");
        assert ConnectionError.http(503).contains("稍后重试");
        SimpleDateFormat clock = new SimpleDateFormat("HH:mm", Locale.ROOT);
        clock.setTimeZone(TimeZone.getTimeZone("UTC"));
        long review = ReviewTime.deadline(500, 15);
        long replacement = ReviewTime.deadline(500, 60);
        assert ReviewTime.deadline(500, -1) == 0 && ReviewTime.deadline(500, 61) == 0;
        assert ReviewTime.status(review, true, 500, 0, clock).equals("预计 00:15 提醒");
        assert ReviewTime.status(replacement, true, 500, 0, clock).equals("预计 01:00 提醒");
        assert ReviewTime.status(review, true, review + 1, 0, clock).contains("等待");
        assert ReviewTime.status(review, false, 0, 0, clock).contains("暂无"); // reboot
        assert !ReviewTime.matches(0, 0) && !ReviewTime.matches(0, review);
        assert !ReviewTime.matches(replacement, review) && ReviewTime.matches(replacement, replacement);
        System.out.println("Android review times, delayed, replaced, cancelled and stale reminders passed");
        System.out.println("Android favorites, switching, retry and error messages passed");
    }
}
