package io.hopaxis.mobile;

import android.Manifest;
import android.app.Activity;
import android.app.AlertDialog;
import android.app.KeyguardManager;
import android.content.ActivityNotFoundException;
import android.content.Intent;
import android.content.SharedPreferences;
import android.content.pm.PackageManager;
import android.graphics.Bitmap;
import android.net.Uri;
import android.net.http.SslError;
import android.os.Build;
import android.os.Bundle;
import android.provider.Settings;
import android.text.InputType;
import android.text.TextUtils;
import android.view.Gravity;
import android.view.View;
import android.view.WindowManager;
import android.webkit.*;
import android.widget.*;

import java.io.ByteArrayInputStream;
import java.io.IOException;
import java.util.Collections;
import java.util.Map;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.Future;

public final class MainActivity extends Activity {
    private SharedPreferences prefs;
    private Controllers controllers;
    private LinearLayout root;
    private WebView panel;
    private int delay;
    private static final int VERIFY = 42;
    private DeviceLock lock;
    private AlertDialog dialog;
    private final ExecutorService updates = Executors.newSingleThreadExecutor();
    private Future<?> updateTask;
    private boolean updateRequested;
    private boolean resumed;

    @Override public void onCreate(Bundle state) {
        super.onCreate(state);
        getWindow().addFlags(WindowManager.LayoutParams.FLAG_SECURE);
        prefs = getSharedPreferences("controller", MODE_PRIVATE);
        root = new LinearLayout(this);
        root.setOrientation(LinearLayout.VERTICAL);
        if (Build.VERSION.SDK_INT >= 30) {
            getWindow().setDecorFitsSystemWindows(false);
            root.setOnApplyWindowInsetsListener((view, insets) -> {
                android.graphics.Insets i = insets.getInsets(android.view.WindowInsets.Type.systemBars()
                        | android.view.WindowInsets.Type.displayCutout() | android.view.WindowInsets.Type.ime());
                view.setPadding(i.left, i.top, i.right, i.bottom);
                return insets;
            });
        }
        setContentView(root);
        WebView.setWebContentsDebuggingEnabled(false);
        ServiceWorkerWebSettings worker = ServiceWorkerController.getInstance().getServiceWorkerWebSettings();
        worker.setAllowFileAccess(false);
        worker.setAllowContentAccess(false);
        worker.setBlockNetworkLoads(true);
        controllers = new Controllers(prefs.getAll());
        lock = new DeviceLock(getSharedPreferences("security", MODE_PRIVATE).getBoolean("deviceLock", false));
        enter();
    }

    private void enter() {
        if (lock.locked()) {
            clear();
            root.setGravity(Gravity.CENTER);
            root.addView(label("HopAxis 已锁定", 22));
            root.addView(button("验证设备并解锁", () -> verify(DeviceLock.Action.UNLOCK)));
        } else if (controllers.current() == null) configure(null, "");
        else connect(controllers.current());
    }

    private void verify(DeviceLock.Action action) {
        KeyguardManager manager = getSystemService(KeyguardManager.class);
        if (!manager.isDeviceSecure()) {
            message("请先在系统设置中设置设备屏幕锁，然后重试。");
            return;
        }
        if (!lock.begin(action, true)) return;
        Intent intent = manager.createConfirmDeviceCredentialIntent("HopAxis", "请验证设备身份");
        try {
            if (intent != null) {
                startActivityForResult(intent, VERIFY);
                return;
            }
        } catch (ActivityNotFoundException | SecurityException ignored) {}
        lock.finish(false, null);
        message("设备验证不可用，请检查系统屏幕锁。");
    }

    @Override protected void onActivityResult(int code, int result, Intent data) {
        super.onActivityResult(code, result, data);
        if (code != VERIFY) return;
        boolean verified = result == RESULT_OK && getSystemService(KeyguardManager.class).isDeviceSecure();
        if (!lock.finish(verified, enabled -> getSharedPreferences("security", MODE_PRIVATE)
                .edit().putBoolean("deviceLock", enabled).commit())) {
            message("验证未完成或设置保存失败，请重试。");
        }
        enter();
    }

    @Override protected void onPause() {
        resumed = false;
        if (lock.enabled()) {
            root.setVisibility(View.INVISIBLE);
            if (dialog != null) dialog.dismiss();
        }
        super.onPause();
    }

    @Override protected void onStop() {
        if (lock.enabled() && !lock.locked()) {
            lock.background();
            enter();
            CookieManager.getInstance().removeAllCookies(null);
            WebStorage.getInstance().deleteAllData();
        }
        super.onStop();
    }

    @Override protected void onResume() {
        super.onResume();
        resumed = true;
        root.setVisibility(View.VISIBLE);
    }

    private AlertDialog show(AlertDialog.Builder builder) {
        dialog = builder.create();
        dialog.getWindow().addFlags(WindowManager.LayoutParams.FLAG_SECURE);
        dialog.show();
        return dialog;
    }

    private void clear() {
        controllers.invalidate();
        if (updateTask != null) updateTask.cancel(true);
        updateTask = null;
        updateRequested = false;
        delay = 0;
        if (dialog != null) dialog.dismiss();
        dialog = null;
        root.setGravity(Gravity.TOP);
        root.removeAllViews();
        if (panel == null) return;
        WebView old = panel;
        panel = null;
        old.stopLoading();
        old.clearHistory();
        old.clearSslPreferences();
        old.clearCache(true);
        old.destroy();
    }

    private void message(String text) {
        Toast.makeText(this, text, Toast.LENGTH_LONG).show();
    }

    private int dp(int n) { return Math.round(n * getResources().getDisplayMetrics().density); }

    private Button button(String text, Runnable action) {
        Button b = new Button(this, null, android.R.attr.borderlessButtonStyle);
        b.setText(text);
        b.setTextColor(getColor(R.color.accent));
        b.setMinWidth(0);
        b.setMinimumWidth(0);
        b.setPadding(dp(12), 0, dp(12), 0);
        b.setOnClickListener(v -> action.run());
        return b;
    }

    private TextView label(String text, int size) {
        TextView l = new TextView(this);
        l.setText(text);
        l.setTextSize(size);
        l.setTextColor(getColor(R.color.text));
        l.setPadding(0, dp(6), 0, dp(6));
        return l;
    }

    private void persist() {
        SharedPreferences.Editor editor = prefs.edit().clear();
        for (Map.Entry<String, String> entry : controllers.preferences().entrySet())
            editor.putString(entry.getKey(), entry.getValue());
        editor.apply();
    }

    private EditText nameInput(String name) {
        EditText input = new EditText(this);
        input.setSingleLine(true);
        input.setHint("控制器名称（选填，最多 32 个字符）");
        input.setText(name);
        return input;
    }

    private boolean save(Controller c, EditText input) {
        String name = input.getText().toString();
        if (!Controllers.validName(name)) {
            input.setError("名称最多 32 个字符，不能包含控制字符。");
            return false;
        }
        controllers.save(c, name);
        persist();
        return true;
    }

    private void rename(Controller c, String name) {
        EditText input = nameInput(name);
        AlertDialog dialog = show(new AlertDialog.Builder(this).setTitle("修改名称")
                .setMessage(c.origin).setView(input).setNegativeButton("取消", null)
                .setPositiveButton("保存", null));
        dialog.getButton(AlertDialog.BUTTON_POSITIVE).setOnClickListener(v -> {
            if (save(c, input)) {
                dialog.dismiss();
                configure(null, "");
            }
        });
    }

    private void configure(Controller failed, String error) {
        clear();
        ScrollView scroll = new ScrollView(this);
        LinearLayout form = new LinearLayout(this);
        form.setOrientation(LinearLayout.VERTICAL);
        form.setPadding(dp(24), dp(28), dp(24), dp(24));
        scroll.addView(form);
        root.addView(scroll);
        ImageView logo = new ImageView(this);
        logo.setImageResource(R.drawable.axis);
        form.addView(logo, dp(52), dp(52));
        form.addView(label("HopAxis", 28));
        form.addView(label(clientVersion(), 14));
        form.addView(button(lock.enabled() ? "关闭设备验证锁" : "开启设备验证锁",
                () -> verify(lock.enabled() ? DeviceLock.Action.DISABLE : DeviceLock.Action.ENABLE)));
        form.addView(label("开启后，启动或从后台返回时需验证设备并重新登录。", 14));
        if (failed != null) {
            form.addView(label("未能连接控制器", 21));
            form.addView(label(failed.origin, 15));
            TextView failure = label(error, 15);
            failure.setTextColor(getColor(R.color.error));
            form.addView(failure);
            form.addView(button("重试连接", () -> connect(failed)));
        }
        form.addView(label("添加控制器", 21));
        form.addView(label("请输入可信的 HTTPS 根地址。登录将在控制器的面板中完成。", 15));
        EditText input = new EditText(this);
        input.setSingleLine(true);
        input.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_URI);
        input.setHint("https://panel.example.com:9810");
        input.setContentDescription("控制器 HTTPS 地址");
        form.addView(input);
        EditText name = nameInput("");
        form.addView(name);
        Button open = button("连接并保存地址", () -> {
            Controller c = Controller.parse(input.getText().toString());
            if (c == null) {
                input.setError("仅支持 HTTPS 域名或 IPv4 和可选端口，请去掉路径、凭据和参数。");
                return;
            }
            if (controllers.favorites().containsKey(c.origin) && name.getText().toString().trim().isEmpty())
                connect(c);
            else if (save(c, name)) connect(c);
        });
        open.setTextColor(getColor(R.color.on_accent));
        open.setBackgroundColor(getColor(R.color.accent));
        form.addView(open);
        if (!controllers.favorites().isEmpty()) form.addView(label("已收藏", 21));
        for (Map.Entry<String, String> item : controllers.favorites().entrySet()) {
            Controller c = Controller.parse(item.getKey());
            String title = item.getValue();
            if (!title.isEmpty()) form.addView(label(title, 18));
            form.addView(label(c.origin, 15));
            LinearLayout row = new LinearLayout(this);
            row.addView(button("连接", () -> connect(c)));
            row.addView(button("改名", () -> rename(c, title)));
            row.addView(button("移除", () -> show(new AlertDialog.Builder(this)
                    .setTitle("移除此收藏？").setMessage(c.origin).setNegativeButton("取消", null)
                    .setPositiveButton("移除", (dialog, which) -> {
                        controllers.forget(c);
                        persist();
                        configure(null, "");
                    }))));
            form.addView(row);
        }
    }

    private void disconnect() {
        clear();
        controllers.disconnect();
        persist();
        Reminder.cancel(this);
        CookieManager.getInstance().removeAllCookies(null);
        WebStorage.getInstance().deleteAllData();
    }

    private String clientVersion() {
        return "Android " + AppVersion.TAG + (AppVersion.DEV ? " · 开发测试包" : "");
    }

    private void showUpdate(MobileUpdate update, Button notice) {
        String page = update.releasePage();
        String note = AppVersion.DEV ? "正式版与开发包分开安装，收藏不会迁移。" :
                "请核对发布信息，仅安装签名一致的正式包。";
        show(new AlertDialog.Builder(this).setTitle(update.message)
                .setMessage("当前版本  " + clientVersion() + "\n\n" + note
                        + "\n将离开应用，前往官方发布页查看 HopAxis-android.apk。\n\n" + page)
                .setNegativeButton(update.available == null ? "关闭" : "稍后再说",
                        (d, which) -> notice.setVisibility(View.GONE))
                .setPositiveButton("打开发布页", (d, which) -> {
                    if (!resumed || lock.locked()) return;
                    try {
                        startActivity(new Intent(Intent.ACTION_VIEW, Uri.parse(page))
                                .addCategory(Intent.CATEGORY_BROWSABLE));
                    } catch (ActivityNotFoundException | SecurityException ignored) {
                        message("无法打开发布页，请检查系统浏览器。");
                    }
                }));
    }

    private void checkUpdates(Controller controller, Button notice, boolean manual) {
        if (manual) {
            updateRequested = true;
            message("正在检查 Android 版本…");
        }
        if (updateTask != null) return;
        updateTask = updates.submit(() -> {
            MobileUpdate update = MobileUpdate.check(controller);
            root.post(() -> {
                // Each connection owns its own notice, even after reconnecting to the same origin.
                if (notice.getParent() != root || isDestroyed() || lock.locked()) return;
                updateTask = null;
                notice.setVisibility(update.available == null ? View.GONE : View.VISIBLE);
                notice.setText(update.message + " · 查看");
                notice.setOnClickListener(v -> showUpdate(update, notice));
                boolean requested = updateRequested;
                updateRequested = false;
                if (requested && resumed && (dialog == null || !dialog.isShowing())) showUpdate(update, notice);
            });
        });
    }

    private void connect(Controller c) {
        if (lock.locked()) return;
        clear();
        controllers.select(c);
        persist();
        LinearLayout bar = new LinearLayout(this);
        bar.setGravity(Gravity.CENTER_VERTICAL);
        bar.setPadding(dp(12), 0, 0, 0);
        TextView host = label(c.origin.substring(8), 14);
        host.setSingleLine(true);
        host.setEllipsize(TextUtils.TruncateAt.MIDDLE);
        host.setMinimumHeight(dp(48));
        host.setGravity(Gravity.CENTER_VERTICAL);
        Button notice = button("", () -> {});
        notice.setVisibility(View.GONE);
        String name = controllers.favorites().get(c.origin);
        host.setOnClickListener(v -> show(new AlertDialog.Builder(this)
                .setTitle(name.isEmpty() ? "当前控制器" : name)
                .setMessage(c.origin + "\n" + clientVersion()).setPositiveButton("关闭", null)
                .setNegativeButton("检查更新", (d, which) -> checkUpdates(c, notice, true))
                .setNeutralButton("切换账号", (d, which) -> {
                    disconnect();
                    connect(c);
                })));
        bar.addView(host, new LinearLayout.LayoutParams(0, -2, 1));
        bar.addView(button("刷新", () -> { if (panel != null) panel.reload(); }));
        bar.addView(button("提醒", this::remind));
        bar.addView(button("切换", () -> {
            disconnect();
            configure(null, "");
        }));
        root.addView(bar);
        root.addView(notice, -1, -2);
        ProgressBar loading = new ProgressBar(this, null, android.R.attr.progressBarStyleHorizontal);
        loading.setIndeterminate(true);
        root.addView(loading, -1, dp(3));
        // Cookies ignore port numbers. Always finish clearing before opening another origin.
        WebStorage.getInstance().deleteAllData();
        controllers.afterCookieRemoval(done -> CookieManager.getInstance().removeAllCookies(ignored -> done.run()), () -> {
            if (isDestroyed() || lock.locked()) return;
            PanelBundle bundle = new PanelBundle(c);
            panel = new WebView(this);
            panel.setSaveEnabled(false);
            panel.setImportantForAutofill(View.IMPORTANT_FOR_AUTOFILL_NO_EXCLUDE_DESCENDANTS);
            WebSettings settings = panel.getSettings();
            settings.setAllowFileAccess(false);
            settings.setAllowContentAccess(false);
            settings.setAllowFileAccessFromFileURLs(false);
            settings.setAllowUniversalAccessFromFileURLs(false);
            settings.setMixedContentMode(WebSettings.MIXED_CONTENT_NEVER_ALLOW);
            settings.setGeolocationEnabled(false);
            settings.setSupportMultipleWindows(true);
            settings.setJavaScriptCanOpenWindowsAutomatically(false);
            settings.setDomStorageEnabled(false);
            settings.setCacheMode(WebSettings.LOAD_NO_CACHE);
            settings.setJavaScriptEnabled(true);
            CookieManager.getInstance().setAcceptThirdPartyCookies(panel, false);
            panel.setDownloadListener((url, agent, disposition, mime, size) -> message("请在受信任的桌面浏览器下载文件。"));
            panel.setWebViewClient(new WebViewClient() {
                private boolean checked;

                @Override public boolean shouldOverrideUrlLoading(WebView view, WebResourceRequest r) {
                    return !r.isForMainFrame() || !c.allows(r.getUrl().toString(), true);
                }

                @Override public WebResourceResponse shouldInterceptRequest(WebView view, WebResourceRequest r) {
                    String url = r.getUrl().toString();
                    if (r.isForMainFrame() && c.allows(url, true) && "GET".equals(r.getMethod())) {
                        boolean local = bundle.probe();
                        root.post(() -> {
                            if (panel == view) host.setText(c.origin.substring(8) + (local ? " · 内置" : " · 在线"));
                        });
                    }
                    String path = bundle.route(url, r.getMethod(), r.isForMainFrame());
                    if (path == null) return null;
                    if (!path.isEmpty()) {
                        try {
                            return new WebResourceResponse(PanelBundle.mime(path), "UTF-8", 200, "OK",
                                    PanelBundle.headers(), getAssets().open("panel/" + path));
                        } catch (IOException missing) {
                            fail(view, "内置控制台资源损坏，请重新安装可信版本。");
                        }
                    }
                    return new WebResourceResponse("text/plain", "UTF-8", 403, "Blocked",
                            Collections.emptyMap(), new ByteArrayInputStream(new byte[0]));
                }

                private void fail(WebView view, String reason) {
                    root.post(() -> {
                        if (view != panel || isDestroyed()) return;
                        disconnect();
                        configure(c, reason);
                    });
                }

                @Override public void onPageStarted(WebView view, String url, Bitmap icon) {
                    if (!c.allows(url, true)) {
                        view.stopLoading();
                        fail(view, "已阻止非控制台页面。");
                    } else loading.setVisibility(View.VISIBLE);
                }

                @Override public void onPageFinished(WebView view, String url) {
                    loading.setVisibility(View.GONE);
                    if (view == panel && !checked && c.allows(url, true)) {
                        checked = true;
                        checkUpdates(c, notice, false);
                    }
                }

                @Override public void onReceivedSslError(WebView view, SslErrorHandler handler, SslError error) {
                    handler.cancel();
                    fail(view, "无法验证证书，请检查主机名和系统信任链。");
                }

                @Override public void onReceivedError(WebView view, WebResourceRequest r, WebResourceError error) {
                    if (r.isForMainFrame()) fail(view, ConnectionError.network(error.getErrorCode()));
                }

                @Override public void onReceivedHttpError(WebView view, WebResourceRequest r, WebResourceResponse res) {
                    if (r.isForMainFrame()) fail(view, ConnectionError.http(res.getStatusCode()));
                }
            });
            root.addView(panel, new LinearLayout.LayoutParams(-1, 0, 1));
            panel.loadUrl(c.origin + "/");
        });
    }

    private void remind() {
        show(new AlertDialog.Builder(this).setTitle(Reminder.status(this))
            .setItems(new String[]{"15 分钟后复查线路", "1 小时后复查线路", "取消已有提醒"}, (dialog, index) -> {
                if (index == 2) {
                    Reminder.cancel(this);
                    message("已取消提醒");
                    return;
                }
                delay = index == 0 ? 15 : 60;
                if (Build.VERSION.SDK_INT >= 33
                        && checkSelfPermission(Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED)
                    requestPermissions(new String[]{Manifest.permission.POST_NOTIFICATIONS}, 1);
                else schedule(true);
            }));
    }

    private void schedule(boolean granted) {
        int minutes = delay;
        delay = 0;
        if (lock.locked() || controllers.current() == null || minutes == 0) return;
        if (granted && Reminder.schedule(this, minutes)) {
            message(Reminder.status(this) + "，省电模式可能延迟送达。");
            return;
        }
        show(new AlertDialog.Builder(this).setTitle("未能设置提醒")
                .setMessage("请允许 HopAxis 通知并开启「线路复查」类别，然后重新设置提醒。")
                .setNegativeButton("关闭", null)
                .setPositiveButton("通知设置", (d, which) -> {
                    try {
                        startActivity(new Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS)
                                .putExtra(Settings.EXTRA_APP_PACKAGE, getPackageName()));
                    } catch (ActivityNotFoundException | SecurityException ignored) {
                        message("请在系统设置中允许 HopAxis 通知。");
                    }
                }));
    }

    @Override public void onRequestPermissionsResult(int code, String[] permissions, int[] results) {
        super.onRequestPermissionsResult(code, permissions, results);
        if (code == 1 && delay > 0)
            schedule(results.length > 0 && results[0] == PackageManager.PERMISSION_GRANTED);
    }

    @Override protected void onDestroy() {
        clear();
        updates.shutdownNow();
        super.onDestroy();
    }
}
