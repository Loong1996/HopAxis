import { request } from "./api.js";
import { editProfile, inspectPorts, probeControl } from "./work-inventory.js";
import { h, button, confirmAction, toast } from "./ui.js";
import { call, field, hint, line, workSheet } from "./shared.js";
import { fill, sshHostShortcut, usable } from "./endpoints.js";

// This always addresses the panel host, even while viewing a remote node.
export function editLocalName(record, done) {
  const w = workSheet("编辑本机名称", "entry-sheet local-name-sheet");
  const name = h("input", {
    type: "text",
    value: record.local_name,
    placeholder: record.hostname || "本机",
    autocomplete: "off",
    autocapitalize: "none",
    spellcheck: "false",
    "aria-label": "本机名称",
  });
  const count = h("span", { class: "hint" });
  const reset = button(
    "恢复系统主机名",
    null,
    () => {
      name.value = "";
      reflect();
      name.focus();
    },
    "link",
  );
  const save = button(
    "保存名称",
    "check",
    () =>
      w.run(
        async () => {
          const value = name.value.trim();
          const result = await request(
            "/api/peers/name",
            "PUT",
            { name: value, previous: record.local_name },
            w.signal,
          );
          if (!w.dlg.open) return;
          w.dlg.close();
          toast(value ? "本机名称已保存" : "已恢复系统主机名");
          done(result);
        },
        save,
        true,
      ),
    "primary",
  );
  function reflect() {
    const length = [...name.value.trim()].length;
    count.textContent = length + " / 64";
    reset.disabled = !name.value;
    save.disabled = length > 64 || name.value.trim() === record.local_name;
    w.error.textContent = length > 64 ? "本机名称最多 64 个字符。" : "";
  }
  name.oninput = reflect;
  name.onkeydown = (e) => {
    if (e.key === "Enter" && !e.isComposing) {
      e.preventDefault();
      save.click();
    }
  };
  w.body.replaceChildren(
    field("本机名称", name),
    line(reset, count),
    hint(
      "系统主机名为 ",
      h("bdi", {}, record.hostname || "本机"),
      "。别名会显示在面板、授权应用和新配对中。已配对的服务器保留各自的备注。",
    ),
  );
  w.actions(save);
  reflect();
  name.focus();
  name.select();
}

// Suggestions only. A management hostname is never adopted automatically.
function addressChoices(ctx, server, input, signal, legacy, profile) {
  const actions = line();
  actions.classList.add("address-choices");
  const seen = new Set();
  const add = (value, label) => {
    if (!usable(value) || seen.has(value)) return;
    seen.add(value);
    actions.append(button(label + " " + value, null, () => fill(input, value), "secondary"));
  };
  for (const value of legacy) add(value, "旧地址");
  if (!server) add(location.hostname.replace(/^\[|\]$/g, ""), "面板域名");
  else {
    const ssh = sshHostShortcut(ctx, server, input, signal);
    if (ssh) actions.append(ssh);
  }
  for (const a of profile?.addresses || []) if (a.kind === "public" && a.host !== input.value) add(a.host, "已有地址");
  return actions;
}

export function editEntry(ctx, server, name, done) {
  const w = workSheet("服务器地址与线路", "entry-sheet server-lines");
  const id = server?.id || "local";
  const load = () =>
    w.run(async () => {
      w.loading();
      if (ctx.dirty?.() && (ctx.server || "local") === id) {
        w.body.replaceChildren(hint("请先保存或放弃当前页面的修改，再编辑这台服务器的对外地址。"));
        return;
      }
      const [cfg, directory] = await Promise.all([
        call(id, "/api/settings", "GET", undefined, undefined, w.signal),
        ctx.owner && !ctx.user.legacy
          ? request("/api/work/profiles", "GET", undefined, w.signal).catch(() => null)
          : null,
      ]);
      if (w.signal.aborted) return;
      if (cfg.entry_host === undefined || !cfg.revision) {
        w.body.replaceChildren(hint("请先升级这台服务器的 realmctl，再设置对外地址。"));
        return;
      }
      const legacy = cfg.legacy_entry_hosts || [];
      const host = h("input", {
        type: "text", name: "entry_host",
        value: cfg.entry_host,
        placeholder: "域名或 IP，不含端口",
        autocapitalize: "none",
        autocomplete: "off",
        spellcheck: "false",
      });
      const save = button(
        "保存地址",
        "check",
        async () => {
          const address = host.value.trim();
          if (legacy.length && !(await confirmAction(
            address ? "统一对外访问地址？" : "清除旧地址？",
            "会清除各组的旧地址，保留监听和转发配置。", address ? "统一使用" : "清除地址", !address,
          ))) return;
          if (!w.dlg.open || address !== host.value.trim()) return;
          await w.run(
            async () => {
              await call(id, "/api/settings", "PUT", { entry_host: address }, cfg.revision, w.signal);
              if (!w.dlg.open) return;
              w.dlg.close();
              toast(name + " 的对外访问地址已更新");
              done();
            },
            save,
            true,
          );
        },
        "primary",
      );
      host.oninput = () => {
        save.disabled = !legacy.length && host.value.trim() === cfg.entry_host;
        save.lastChild.textContent = legacy.length && !host.value.trim() ? "清除旧地址" : "保存地址";
      };
      host.oninput();
      const row = directory?.items.find((n) => n.server_id === id);
      let options;
      if (row) {
        const probe = probeControl(row.profile);
        probe.input.onchange = () => {
          const enabled = probe.input.checked;
          const before = row.profile;
          w.run(
            async () => {
              try {
                const result = await request(
                  "/api/work/profiles/" + id + "/checks",
                  "PUT",
                  { enabled },
                  w.signal,
                  row.revision,
                );
                row.revision = result.revision;
                probe.set(enabled, enabled);
                row.profile = { ...before, ...probe.read() };
                toast(enabled ? "已允许线路健康检测" : "已关闭线路健康检测");
              } catch (err) {
                probe.set(!!before.probe_entry, !!before.probe_targets);
                throw err;
              }
            },
            null,
            true,
          );
        };
        const advanced = button(
          "高级线路设置",
          "settings",
          () => {
            if (host.value.trim() !== cfg.entry_host) {
              w.error.textContent = "请先保存对外地址，或还原输入后再打开高级设置。";
              return;
            }
            editProfile(
              {
                serverAddressRef: directory.server_address_ref,
                reload: () => {
                  w.dlg.close();
                  done();
                },
              },
              row,
            );
          },
          "link",
        );
        const fixed = row.profile.addresses?.filter(a => a.host).map(a => a.host).join("、");
        options = h(
          "div",
          { class: "line-options" },
          directory.server_defaults && probe.element,
          line(
            advanced,
            button("查询端口", "search", () => inspectPorts(row), "link"),
          ),
          fixed && hint("另有独立线路地址 " + fixed + "，在高级线路设置中维护。"),
        );
      } else if (ctx.owner && !ctx.user.legacy) {
        options = line(hint("线路设置暂不可用。"), button("重新读取", "reload", load, "link"));
      }
      w.body.replaceChildren(
        h("strong", {}, name),
        field("对外访问地址", host),
        hint(legacy.length
          ? "仍在使用分组旧地址。选用其中一个或输入新地址，即可统一。"
          : "转发、下一跳和默认线路共用此地址。修改不会重写已保存的转发。"),
        addressChoices(ctx, server, host, w.signal, legacy, row?.profile),
        options,
      );
      w.actions(save);
      host.focus();
    });
  load();
}
