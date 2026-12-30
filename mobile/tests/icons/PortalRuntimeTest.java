package io.hopaxis.mobile;

import android.app.AlarmManager;
import android.app.NotificationManager;
import android.content.Context;
import android.os.Build;
import android.os.SystemClock;
import org.junit.Test;
import org.junit.runner.RunWith;
import org.robolectric.RobolectricTestRunner;
import org.robolectric.RuntimeEnvironment;
import org.robolectric.annotation.Config;
import org.robolectric.shadow.api.Shadow;
import org.robolectric.shadows.ShadowAlarmManager;
import org.robolectric.shadows.ShadowNotificationManager;
import static org.junit.Assert.*;

@RunWith(RobolectricTestRunner.class)
@Config(sdk = {28, 35}, manifest = Config.NONE)
public class PortalRuntimeTest {
    @Test public void replacesAndCancelsWithoutDelivery() {
        Context app = RuntimeEnvironment.getApplication();
        ShadowAlarmManager alarms = Shadow.extract(app.getSystemService(AlarmManager.class));
        ShadowNotificationManager notices = Shadow.extract(app.getSystemService(NotificationManager.class));
        notices.setNotificationsEnabled(false);
        assertFalse(SubscriptionAlarm.enabled(app));
        notices.setNotificationsEnabled(true);
        assertTrue(SubscriptionAlarm.enabled(app));
        String prefix = "0123456789abcdef0123456789abcdef:";
        Subscription first = Subscription.parse(prefix + "100:2:604910:20:100:0");
        Subscription.Monitor monitor = new Subscription.Monitor(first);
        long base = SystemClock.elapsedRealtime();
        SubscriptionAlarm.update(app, monitor, first);
        assertEquals(2, alarms.getScheduledAlarms().size());
        assertEquals(base + 1000, alarms.peekNextScheduledAlarm().getTriggerAtMs());
        String before = app.getSharedPreferences("subscription",0).getAll().toString();
        assertFalse(before.contains(first.session));
        SubscriptionAlarm.update(app, monitor, first);
        SubscriptionAlarm.update(app, monitor, Subscription.parse("a" + prefix.substring(1) + "100:0:0:0:0:0"));
        assertEquals(before, app.getSharedPreferences("subscription",0).getAll().toString());
        Subscription renewed = Subscription.parse(prefix + "100:2:604980:21:100:0");
        SubscriptionAlarm.update(app, monitor, renewed);
        assertEquals(1, alarms.getScheduledAlarms().size());
        assertEquals(base + 80000, alarms.peekNextScheduledAlarm().getTriggerAtMs());
        SubscriptionAlarm.update(app, monitor, Subscription.parse(prefix + "100:0:0:0:0:0"));
        assertTrue(alarms.getScheduledAlarms().isEmpty());
        SubscriptionAlarm.update(app, monitor, first);
        assertTrue(Reminder.schedule(app, 15));
        SubscriptionAlarm.clear(app);
        assertTrue(app.getSharedPreferences("subscription",0).getAll().isEmpty());
        assertEquals(1, alarms.getScheduledAlarms().size());
        Reminder.cancel(app);
        assertTrue(alarms.getScheduledAlarms().isEmpty());
        assertEquals(0, notices.getActiveNotifications().length);
        System.out.println("PASS Android API " + Build.VERSION.SDK_INT + " automatic alarms, renewal, isolation, cancellation, no delivery");
    }
}
