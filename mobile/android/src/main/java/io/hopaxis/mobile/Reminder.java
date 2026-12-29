package io.hopaxis.mobile;

import android.app.AlarmManager;
import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;
import android.os.SystemClock;

public final class Reminder extends BroadcastReceiver {
    private static final String CHANNEL = "review";

    private static PendingIntent alarm(Context context) {
        return PendingIntent.getBroadcast(context, 1, new Intent(context, Reminder.class),
                PendingIntent.FLAG_IMMUTABLE);
    }

    static void cancel(Context context) {
        context.getSystemService(AlarmManager.class).cancel(alarm(context));
        context.getSystemService(NotificationManager.class).cancel(1);
    }

    static boolean schedule(Context context, int minutes) {
        NotificationManager service = context.getSystemService(NotificationManager.class);
        service.createNotificationChannel(new NotificationChannel(
                CHANNEL, "线路复查", NotificationManager.IMPORTANCE_DEFAULT));
        if (!service.areNotificationsEnabled()
                || service.getNotificationChannel(CHANNEL).getImportance() == NotificationManager.IMPORTANCE_NONE)
            return false;
        context.getSystemService(AlarmManager.class).set(AlarmManager.ELAPSED_REALTIME_WAKEUP,
                SystemClock.elapsedRealtime() + minutes * 60_000L, alarm(context));
        return true;
    }

    @Override public void onReceive(Context context, Intent intent) {
        NotificationManager service = context.getSystemService(NotificationManager.class);
        if (!service.areNotificationsEnabled()) return;
        PendingIntent open = PendingIntent.getActivity(context, 2, new Intent(context, MainActivity.class),
                PendingIntent.FLAG_IMMUTABLE);
        service.notify(1, new Notification.Builder(context, CHANNEL)
                .setContentTitle("HopAxis · 复查线路").setContentText("打开控制台核对节点与变更状态。")
                .setSmallIcon(android.R.drawable.ic_popup_reminder)
                .setVisibility(Notification.VISIBILITY_PRIVATE)
                .setContentIntent(open).setAutoCancel(true).build());
    }
}
