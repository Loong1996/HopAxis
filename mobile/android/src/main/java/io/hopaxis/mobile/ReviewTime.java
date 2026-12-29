package io.hopaxis.mobile;

import java.text.DateFormat;
import java.util.Date;

/** Alarms use elapsed time. Only the displayed clock time depends on the wall clock. */
final class ReviewTime {
    static long deadline(long elapsed, int minutes) {
        if (minutes != 15 && minutes != 60) return 0;
        return elapsed + minutes * 60_000L;
    }

    static boolean matches(long expected, long delivered) {
        return delivered > 0 && delivered == expected;
    }

    static String status(long due, boolean pending, long elapsed, long wall, DateFormat clock) {
        if (due <= 0 || !pending) return "暂无复查提醒";
        long remaining = due - elapsed;
        if (remaining <= 0) return "等待系统发送复查提醒";
        return "预计 " + clock.format(new Date(wall + remaining)) + " 提醒";
    }
}
