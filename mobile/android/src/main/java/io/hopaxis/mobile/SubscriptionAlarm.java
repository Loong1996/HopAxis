package io.hopaxis.mobile;

import android.app.AlarmManager;
import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.content.SharedPreferences;
import android.os.SystemClock;
import java.util.UUID;

/** Separate from the manual review alarm. Only a random cancellation token is persisted. */
public final class SubscriptionAlarm extends BroadcastReceiver {
    static final int EXPIRY = 11, QUOTA = 12;
    private static final String CHANNEL = "subscription";

    private static SharedPreferences storage(Context c) {
        return c.getSharedPreferences(CHANNEL, Context.MODE_PRIVATE);
    }

    static boolean enabled(Context c) {
        NotificationManager service = c.getSystemService(NotificationManager.class);
        service.createNotificationChannel(new NotificationChannel(CHANNEL, "订阅提醒", NotificationManager.IMPORTANCE_DEFAULT));
        NotificationChannel channel = service.getNotificationChannel(CHANNEL);
        return service.areNotificationsEnabled() && channel != null && channel.getImportance() != NotificationManager.IMPORTANCE_NONE;
    }

    static void cancel(Context c, int id) {
        storage(c).edit().remove(String.valueOf(id)).apply();
        PendingIntent old = PendingIntent.getBroadcast(c, id, new Intent(c, SubscriptionAlarm.class),
                PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_NO_CREATE);
        if (old != null) {
            c.getSystemService(AlarmManager.class).cancel(old);
            old.cancel();
        }
        c.getSystemService(NotificationManager.class).cancel(id);
    }

    static void clear(Context c) {
        cancel(c, EXPIRY);
        cancel(c, QUOTA);
    }

    static void update(Context c, Subscription.Monitor monitor, Subscription s) {
        if (!monitor.accepts(s)) return;
        if (monitor.expiry != s.expires) {
            cancel(c, EXPIRY);
            if (s.expires > 0) schedule(c, EXPIRY, s.expiryDelay());
            monitor.expiry = s.expires;
        }
        if (monitor.changedTraffic(s)) {
            cancel(c, QUOTA);
            if (s.low()) schedule(c, QUOTA, 1);
        }
    }

    private static void schedule(Context c, int id, long seconds) {
        String token = UUID.randomUUID().toString();
        Intent intent = new Intent(c, SubscriptionAlarm.class).putExtra("id", id).putExtra("token", token);
        PendingIntent alarm = PendingIntent.getBroadcast(c, id, intent,
                PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_CANCEL_CURRENT);
        storage(c).edit().putString(String.valueOf(id), token).apply();
        c.getSystemService(AlarmManager.class).set(AlarmManager.ELAPSED_REALTIME_WAKEUP,
                SystemClock.elapsedRealtime() + 1000 * seconds, alarm);
    }

    @Override public void onReceive(Context c, Intent intent) {
        int id = intent.getIntExtra("id", 0);
        String token = intent.getStringExtra("token");
        if (id != QUOTA && id != EXPIRY || token == null ||
                !token.equals(storage(c).getString(String.valueOf(id), null))) return;
        cancel(c, id);
        if (!enabled(c)) return;
        PendingIntent open = PendingIntent.getActivity(c, id, new Intent(c, PanelActivity.class),
                PendingIntent.FLAG_IMMUTABLE);
        c.getSystemService(NotificationManager.class).notify(id, new Notification.Builder(c, CHANNEL)
                .setContentTitle("HopAxis · 订阅提醒")
                .setContentText(id == QUOTA ? "流量余量不超过 20%，请打开用户门户核对。" : "订阅临近到期，请打开用户门户核对。")
                .setSmallIcon(R.drawable.axis_mark).setColor(c.getColor(R.color.accent))
                .setCategory(Notification.CATEGORY_REMINDER)
                .setVisibility(Notification.VISIBILITY_PRIVATE)
                .setContentIntent(open).setAutoCancel(true).build());
    }
}
