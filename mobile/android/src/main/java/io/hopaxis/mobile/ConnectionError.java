package io.hopaxis.mobile;

import android.webkit.WebViewClient;

final class ConnectionError {
    static String network(int code) {
        switch (code) {
            case WebViewClient.ERROR_HOST_LOOKUP:
                return "网络离线或域名无法解析。请检查网络和域名，恢复连接后重试。";
            case WebViewClient.ERROR_CONNECT:
                return "无法连接控制器。请确认网络可用，地址、端口正确且服务已启动。";
            case WebViewClient.ERROR_TIMEOUT:
                return "连接超时。请检查网络或稍后重试。";
            case WebViewClient.ERROR_FAILED_SSL_HANDSHAKE:
                return "HTTPS 握手失败。请检查设备时间、证书和主机名。";
            case WebViewClient.ERROR_REDIRECT_LOOP:
                return "页面重复跳转。请检查控制器的 HTTPS 代理配置。";
            default:
                return "连接中断。请检查网络和控制器地址，网络恢复后重试。";
        }
    }

    static String http(int status) {
        String text = "控制台返回 HTTP " + status + "。";
        if (status == 401 || status == 403) return text + "请确认访问权限和代理设置。";
        if (status == 404) return text + "请确认此地址的根路径提供控制台。";
        if (status == 429) return text + "请求过于频繁，请稍后重试。";
        if (status >= 500) return text + "服务暂不可用，请稍后重试。";
        return text + "请检查控制器配置。";
    }
}
