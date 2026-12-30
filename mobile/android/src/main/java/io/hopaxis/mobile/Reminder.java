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
import android.text.format.DateFormat;

public final class Reminder extends BroadcastReceiver {
    private static final String CHANNEL = "review";
    private static final String DUE = "due";

    private static SharedPreferences preferences(Context context) {
        return context.getSharedPreferences(CHANNEL, Context.MODE_PRIVATE);
    }

    private static PendingIntent pending(Context context) {
        return PendingIntent.getBroadcast(context, 1, new Intent(context, Reminder.class),
                PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_NO_CREATE);
    }

    static String status(Context context) {
        long due = preferences(context).getLong(DUE, 0);
        return ReviewTime.status(due, pending(context) != null, SystemClock.elapsedRealtime(),
                System.currentTimeMillis(), DateFormat.getTimeFormat(context));
    }

    static void cancel(Context context) {
        preferences(context).edit().remove(DUE).apply();
        PendingIntent old = pending(context);
        if (old != null) {
            context.getSystemService(AlarmManager.class).cancel(old);
            old.cancel();
        }
        context.getSystemService(NotificationManager.class).cancel(1);
    }

    private static boolean enabled(NotificationManager service) {
        NotificationChannel channel = service.getNotificationChannel(CHANNEL);
        return service.areNotificationsEnabled() && channel != null
                && channel.getImportance() != NotificationManager.IMPORTANCE_NONE;
    }

    static boolean schedule(Context context, int minutes) {
        long due = ReviewTime.deadline(SystemClock.elapsedRealtime(), minutes);
        if (due <= 0) return false;
        NotificationManager service = context.getSystemService(NotificationManager.class);
        service.createNotificationChannel(new NotificationChannel(
                CHANNEL, "线路复查", NotificationManager.IMPORTANCE_DEFAULT));
        if (!enabled(service)) return false;
        PendingIntent alarm = PendingIntent.getBroadcast(context, 1,
                new Intent(context, Reminder.class).putExtra(DUE, due),
                PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_CANCEL_CURRENT);
        context.getSystemService(AlarmManager.class).set(AlarmManager.ELAPSED_REALTIME_WAKEUP,
                due, alarm);
        preferences(context).edit().putLong(DUE, due).apply();
        service.cancel(1);
        return true;
    }

    @Override public void onReceive(Context context, Intent intent) {
        // A broadcast queued just before a switch, cancellation or replacement is stale.
        long due = intent.getLongExtra(DUE, 0);
        if (!ReviewTime.matches(preferences(context).getLong(DUE, 0), due)) return;
        cancel(context);
        NotificationManager service = context.getSystemService(NotificationManager.class);
        if (!enabled(service)) return;
        PendingIntent open = PendingIntent.getActivity(context, 2, new Intent(context, PanelActivity.class),
                PendingIntent.FLAG_IMMUTABLE);
        service.notify(1, new Notification.Builder(context, CHANNEL)
                .setContentTitle("HopAxis · 复查线路").setContentText("打开控制台核对节点与变更状态。")
                .setSmallIcon(R.drawable.axis_mark).setColor(context.getColor(R.color.accent))
                .setCategory(Notification.CATEGORY_REMINDER)
                .setVisibility(Notification.VISIBILITY_PRIVATE)
                .setContentIntent(open).setAutoCancel(true).build());
    }
}
