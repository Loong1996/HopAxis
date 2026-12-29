import { icon } from "./icons.js";
import { roles } from "./shared.js";
import { h, button, iconButton, logo, sheet, themeSwitch } from "./ui.js";

export const fleetPages = {
  "/fleet": ["全局总览", "grid"],
  "/all": ["全部规则", "rules"],
  "/work": ["线路管理", "layers"],
  "/topology": ["网络拓扑", "route"],
  "/traffic": ["流量统计", "traffic"],
  "/alerts": ["告警", "bell"],
};

export const pages = {
  "/rules": ["转发规则", "rules"],
  "/allow": ["白名单", "shield"],
  "/": ["总览", "overview"],
  "/log": ["事件记录", "log"],
  "/settings": ["设置", "settings"],
  ...fleetPages,
};

function serverButton(ctx) {
  const [tone, message] = ctx.health;
  const status = ctx.global || ctx.failed ? message : ctx.server
    ? "远程 · " + (ctx.toggleOnly ? "仅启停" : ctx.readOnly ? "只读" : roles[ctx.ov.access_role]) : "本机 · " + message;
  return h("button", {
    type: "button", class: "server-picker " + tone, title: "切换或管理服务器", "aria-haspopup": "dialog",
    "aria-label": "服务器管理 " + ctx.label + " " + status, onclick: ctx.servers,
  }, h("span", { class: "peer-icon" }, icon(ctx.global ? "grid" : ctx.server ? "server" : "monitor")),
  h("span", { class: "peer-identity" }, h("strong", {}, ctx.label), h("small", {}, status)), icon("unfold", 16));
}

export function mobilePicker(ctx) {
  return h("div", { class: "mobile-picker" }, serverButton(ctx));
}

// Keep the selected machine when crossing between device and fleet pages.
// Accounts without local access can only return to a server in their directory.
function destination(ctx, path) {
  if (Object.hasOwn(fleetPages, path) || ctx.server || ctx.local) return ctx.link(path);
  const first = ctx.data?.servers?.[0];
  return first ? ctx.link(path, first.id) : null;
}

function more(ctx) {
  const dlg = sheet("更多", "more-sheet");
  const group = (name, ...items) => h("section", {}, h("h3", {}, name), h("div", { class: "group" }, items));
  const action = (name, symbol, run) => button(name, symbol, () => { dlg.close(); run(); }, "more-item");
  const page = path => {
    const [label, symbol] = pages[path];
    const href = destination(ctx, path);
    const unread = path === "/alerts" && ctx.data?.alerts?.filter(a => !a.read).length;
    return href && h("a", { href, class: "more-item", "aria-current": path === ctx.page && "page", onclick: () => dlg.close() },
      icon(symbol, 18), label, unread ? h("small", {}, unread) : null);
  };
  const server = ctx.global ? ctx.data?.servers?.find(n => n.id === (ctx.server || "local"))?.name : ctx.label;
  const label = server || ctx.server || (ctx.local ? "本机" : ctx.data?.servers?.[0]?.name);
  const user = ctx.user;
  dlg.append(h("div", { class: "more-body" },
    destination(ctx, "/") && group(label,
      page("/"), page("/log"), page("/settings")),
    user && !user.legacy && group("全部服务器",
      page("/fleet"), page("/all"), (ctx.admin || user.can_approve) && page("/work"), page("/topology"), page("/traffic"), page("/alerts")),
    user && !user.legacy && group("管理端",
      action(ctx.owner ? "服务与登录" : "登录安全", "lock", ctx.services),
      action("应用接入", "code", ctx.apps),
      ctx.admin && action("账号管理", "team", ctx.team)),
    h("footer", {}, h("span", { class: "hint" }, user?.name), action("退出登录", "logout", ctx.signOut))));
  dlg.showModal();
}

export function sidebar() {
  const nav = h("nav", { "aria-label": "主导航" });
  const picker = h("div", { class: "desktop-picker" });
  const brand = h("a", { class: "brand" }, logo(40), h("span", {}, "realmctl", h("span", { class: "ver" }, buildVersion)));
  const links = ["/rules", "/allow"].map(path => {
    const [label, symbol] = pages[path];
    const count = h("span", { class: "count" });
    const link = h("a", {}, icon(symbol, 21), h("span", {}, label), count);
    nav.append(link);
    return { path, link, count };
  });
  let current;
  const servers = h("button", { type: "button", "aria-haspopup": "dialog", onclick: () => current.servers() },
    icon("server", 21), h("span", {}, "服务器"));
  const extra = h("button", { type: "button", "aria-haspopup": "dialog", onclick: () => more(current) },
    icon("more", 21), h("span", {}, "更多"));
  nav.append(servers, extra);
  const node = h("aside", { class: "side glass" }, brand, picker, nav,
    h("div", { class: "side-foot appearance" }, themeSwitch(), iconButton("退出登录", "logout", () => current.signOut())));
  function update(ctx) {
    current = ctx;
    brand.href = destination(ctx, "/rules") || ctx.link("/fleet");
    picker.replaceChildren(serverButton(ctx));
    let selected = ctx.page === "/fleet" ? servers : extra;
    for (const { path, link, count } of links) {
      const href = destination(ctx, path);
      link.hidden = !href;
      if (href) link.href = href;
      if (path === ctx.page) selected = link;
      const total = path === "/rules" ? ctx.ov.rule_count : path === "/allow" ? ctx.ov.allow_count : null;
      count.textContent = total ?? "";
      count.hidden = !total;
    }
    nav.querySelector("[aria-current]")?.removeAttribute("aria-current");
    selected.setAttribute("aria-current", "page");
    const visible = [...nav.children].filter(el => !el.hidden);
    nav.style.setProperty("--items", visible.length);
    nav.style.setProperty("--index", visible.indexOf(selected));
  }
  return { node, update };
}
