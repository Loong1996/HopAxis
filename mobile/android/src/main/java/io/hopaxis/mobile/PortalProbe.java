package io.hopaxis.mobile;

import java.util.UUID;

/** evaluateJavascript cannot await a Promise. Consume a bounded, one-shot
 * result in this top-level document. No native object is exposed to it. */
final class PortalProbe {
    private final String key = "__hopaxis" + UUID.randomUUID().toString().replace("-", "");

    String start(Controller source) {
        if (!source.portal) throw new IllegalArgumentException("Portal only");
        return "(()=>{const k='" + key + "';window[k]='';" + PortalScript.QUERY
                + "('" + source.origin + "',false).then(v=>{window[k]=v;"
                + "setTimeout(()=>delete window[k],15000)});return true})()";
    }

    String collect() {
        return "(()=>{const k='" + key + "',v=window[k];if(v)delete window[k];"
                + "return typeof v==='string'&&v.length<=128?v:'error'})()";
    }

    static String value(String raw) {
        return raw != null && raw.length() >= 2 && raw.length() <= 130
                && raw.startsWith("\"") && raw.endsWith("\"") ? raw.substring(1, raw.length() - 1) : "error";
    }
}
