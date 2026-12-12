"use strict";

const byId = (id) => document.getElementById(id);
const api = "/api/v1";
const states = {ready: "可用", starting: "启动中", stopped: "已停止", missing: "未发现", unknown: "未知"};
const pageSize = 25;
const previews = new Map();
let user = null;
let tab = "devices";
let page = 1;
let grantPage = 1;
let selectedViewer = null;
let deviceVersion = 0;
let grantVersion = 0;
let deviceSignature = "";
let rentalSignature = "";
let poolSignature = "";
let poolVersion = 0;
let tenants = [];

function element(tag, text, css) {
  const node = document.createElement(tag);
  if (text != null) node.textContent = text;
  if (css) node.className = css;
  return node;
}

function action(label, css, handler) {
  const button = element("button", label, css);
  button.type = "button";
  button.addEventListener("click", () => runAction(button, handler));
  return button;
}

function showNotice(message) {
  byId("notice").textContent = message || "";
  byId("notice").hidden = !message;
}

async function runAction(button, handler) {
  button.disabled = true;
  try {
    await handler();
  } catch (error) {
    handleError(error);
  } finally {
    if (button.isConnected) button.disabled = false;
  }
}

function handleError(error) {
  if (error.status === 401 && user) showSession(null);
  showNotice(error.message || "请求失败，请重试");
}

async function request(path, {method = "GET", body, keepalive} = {}) {
  const headers = {};
  if (body !== undefined) headers["Content-Type"] = "application/json";
  if (user && method !== "GET") headers["X-CSRF-Token"] = user.csrf;
  const response = await fetch(api + path, {
    method, headers, credentials: "same-origin", cache: "no-store", keepalive,
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  if (!response.ok) {
    const payload = await response.json().catch(() => ({}));
    const fallback = {401: "请重新登录", 403: "没有操作权限", 404: "实例或会话不可用", 422: "请检查表单内容"};
    const detail = typeof payload.detail === "string" && payload.detail !== "Not Found" ? payload.detail : null;
    const error = new Error(detail || fallback[response.status] || "服务暂时不可用");
    error.status = response.status;
    throw error;
  }
  return response;
}

function badge(text, style) {
  return element("span", text, "badge " + (style || ""));
}

function table(target, columns, rows, empty) {
  if (!rows.length) {
    target.replaceChildren(element("p", empty, "empty"));
    return;
  }
  const wrap = element("div", null, "table-scroll");
  const list = element("table");
  const headings = list.createTHead().insertRow();
  for (const title of columns) {
    const cell = element("th", title);
    cell.scope = "col";
    headings.append(cell);
  }
  const body = list.createTBody();
  for (const values of rows) {
    const row = body.insertRow();
    for (const value of values) {
      const cell = row.insertCell();
      cell.append(value instanceof Node ? value : document.createTextNode(value ?? "—"));
    }
  }
  wrap.append(list);
  target.replaceChildren(wrap);
}

function timeLabel(timestamp) {
  return timestamp ? new Date(timestamp * 1000).toLocaleTimeString("zh-CN", {hour12: false}) : "—";
}

function showSession(next) {
  if (user && !next) closeAll();
  user = next;
  selectedViewer = null;
  page = 1;
  if (!user && byId("tokenDialog").open) byId("tokenDialog").close();
  if (!user && byId("editDeadlineDialog").open) byId("editDeadlineDialog").close();
  byId("loginPanel").hidden = Boolean(user);
  byId("navigation").hidden = !user;
  byId("account").hidden = !user;
  byId("adminTab").hidden = user?.role !== "admin";
  byId("myRentals").hidden = user?.role !== "tenant";
  byId("accountName").textContent = user?.username || "";
  byId("filters").reset();
  byId("grantTable").replaceChildren();
  byId("hosts").replaceChildren();
  byId("users").replaceChildren();
  byId("deviceTable").replaceChildren();
  byId("deviceCount").textContent = "";
  deviceSignature = "";
  rentalSignature = "";
  poolSignature = "";
  tenants = [];
  const enrollForm = byId("enrollForm");
  const issueForm = byId("issueRentalForm");
  enrollForm.reset();
  issueForm.reset();
  choices(enrollForm.elements.instance_id, "选择要加入的实例", []);
  choices(issueForm.elements.instance_id, "选择空闲实例", []);
  choices(issueForm.elements.tenant_id, "选择租户", []);
  byId("myRentalsTable").replaceChildren();
  byId("rentalPoolTable").replaceChildren();
  switchTab("devices");
}

function switchTab(next) {
  tab = next;
  const devices = next === "devices";
  byId("devicesPanel").hidden = !(user && devices);
  byId("adminPanel").hidden = !(user && !devices);
  for (const [id, active] of [["devicesTab", devices], ["adminTab", !devices]]) {
    byId(id).classList.toggle("selected", active);
    if (active) byId(id).setAttribute("aria-current", "page");
    else byId(id).removeAttribute("aria-current");
  }
  byId("grantsPanel").hidden = !selectedViewer;
  if (!user) return;
  if (devices) loadDevices().catch(handleError);
  else {
    closeAll();
    loadAdmin().catch(handleError);
  }
}

function deviceRows(items) {
  return items.map((item) => [
    item.name, item.host_name, item.vm_index,
    badge(item.host_online ? "在线" : "离线", item.host_online ? "ok" : ""),
    badge(states[item.state] || item.state, item.state === "ready" ? "ok" : item.state === "starting" ? "warn" : ""),
    timeLabel(item.host_seen), timeLabel(item.instance_seen),
    item.frame_at ? timeLabel(item.frame_at) + (item.frame_fresh ? "" : " · 过期") : "—",
    action(previews.has(item.id) ? "关闭预览" : "预览", "secondary", () => togglePreview(item)),
  ]);
}

async function loadDevices() {
  if (!user || tab !== "devices") return;
  const version = ++deviceVersion;
  const currentUser = user;
  const params = new URLSearchParams();
  for (const [key, value] of new FormData(byId("filters"))) {
    if (value) params.set(key, value);
  }
  params.set("page", page);
  params.set("size", pageSize);
  const [data, rentals] = await Promise.all([
    request("/instances?" + params).then((response) => response.json()),
    currentUser.role === "tenant" ? request("/rentals").then((response) => response.json()) : Promise.resolve(null),
  ]);
  if (version !== deviceVersion || currentUser !== user || tab !== "devices") return;
  if (rentals) renderMyRentals(rentals);
  const pages = Math.max(1, Math.ceil(data.total / pageSize));
  if (page > pages) {
    page = pages;
    return loadDevices();
  }
  const host = byId("hostFilter");
  const hostOptions = JSON.stringify(data.hosts);
  if (host.dataset.options !== hostOptions) {
    const selected = host.value;
    host.replaceChildren(new Option("全部主机", ""), ...data.hosts.map((value) => new Option(value.name, value.id)));
    host.dataset.options = hostOptions;
    if (data.hosts.some((value) => value.id === selected)) host.value = selected;
    if (selected && !host.value) return loadDevices();
  }
  byId("deviceCount").textContent = "共 " + data.total + " 个实例";
  byId("pageLabel").textContent = page + " / " + pages;
  byId("previousPage").disabled = page <= 1;
  byId("nextPage").disabled = page >= pages;
  const signature = JSON.stringify([data.items, Array.from(previews.keys())]);
  if (signature !== deviceSignature) {
    deviceSignature = signature;
    table(byId("deviceTable"), ["实例", "主机", "编号", "主机状态", "实例状态", "主机最近在线", "实例最近上报", "画面更新", "操作"],
      deviceRows(data.items), "当前没有可查看的实例");
  }
  for (const dataItem of data.items) {
    const item = previews.get(dataItem.id);
    if (item) {
      item.device = dataItem;
      item.caption.textContent = dataItem.host_name + " · #" + dataItem.vm_index;
    }
  }
}

function clearImage(item, message) {
  clearTimeout(item.imageTimer);
  if (item.url) URL.revokeObjectURL(item.url);
  item.url = null;
  item.image.removeAttribute("src");
  item.image.hidden = true;
  item.placeholder.textContent = message;
  item.placeholder.hidden = false;
}

function release(item) {
  if (item.stopVideo) item.stopVideo();
  item.stopVideo = null;
  item.canvas.hidden = true;
  const lease = item.lease;
  item.lease = null;
  item.renewed = 0;
  if (lease && user) request("/previews/" + lease, {method: "DELETE", keepalive: true}).catch(() => {});
}

function closePreview(id) {
  const item = previews.get(id);
  if (!item) return;
  previews.delete(id);
  clearImage(item, "");
  release(item);
  item.root.remove();
  byId("previewsPanel").hidden = !previews.size;
  loadDevices().catch(handleError);
}

function closeAll() {
  for (const item of previews.values()) {
    clearImage(item, "");
    release(item);
  }
  previews.clear();
  byId("previews").replaceChildren();
  byId("previewsPanel").hidden = true;
}

function togglePreview(device) {
  if (previews.has(device.id)) return closePreview(device.id);
  const root = element("article", null, "panel preview-card");
  const heading = element("div", null, "section-heading");
  heading.append(element("h3", device.name, "preview-name"), action("关闭", "quiet", () => closePreview(device.id)));
  const screen = element("div", null, "screen");
  const image = element("img");
  image.alt = device.name + "的当前画面";
  image.hidden = true;
  const canvas = element("canvas");
  canvas.setAttribute("role", "img");
  canvas.setAttribute("aria-label", device.name + "的实时画面");
  canvas.hidden = true;
  const placeholder = element("p", "正在等待画面");
  const caption = element("p", device.host_name + " · #" + device.vm_index, "preview-caption");
  screen.append(image, canvas, placeholder);
  root.append(heading, screen, caption);
  const item = {device, root, caption, image, canvas, placeholder, lease: null, renewed: 0, url: null, busy: false};
  previews.set(device.id, item);
  byId("previews").append(root);
  byId("previewsPanel").hidden = false;
  loadDevices().catch(handleError);
  refreshPreview(item);
}

function currentPreview(item) {
  return previews.get(item.device.id) === item && !document.hidden;
}

function waitingMessage(device) {
  if (!device.host_online) return "主机离线，等待恢复";
  if (device.state !== "ready") return states[device.state] || "等待设备状态";
  if (device.capture_state === "error") return "采集暂时失败，正在重试";
  if (device.capture_state === "waiting") return "正在等待采集";
  return "正在等待画面";
}

async function refreshPreview(item) {
  if (item.busy || item.unsupported || !currentPreview(item)) return;
  item.busy = true;
  try {
    if (!item.lease) {
      let data;
      try {
        data = await (await request("/instances/" + item.device.id + "/previews", {method: "POST"})).json();
      } catch (error) {
        if (error.status === 404) {
          closePreview(item.device.id);
          showNotice("该实例已不可预览");
          return;
        }
        throw error;
      }
      item.lease = data.id;
      item.mode = data.mode;
      item.renewed = performance.now();
      if (!currentPreview(item)) {
        release(item);
        return;
      }
    }
    const lease = item.lease;
    const path = "/previews/" + lease;
    if (performance.now() - item.renewed >= 5000) {
      await request(path, {method: "PUT"});
      item.renewed = performance.now();
    }
    if (!currentPreview(item) || item.lease !== lease) return;
    if (item.mode === "video") {
      showLiveVideo(item, path, lease);
      return;
    }
    const started = performance.now();
    const frame = await request(path + "/frame");
    if (frame.headers.get("X-Preview-Mode") === "video" && currentPreview(item) && lease === item.lease) {
      item.mode = "video";
      showLiveVideo(item, path, lease);
      return;
    }
    const data = frame.status === 204 ? null : await frame.blob();
    if (!currentPreview(item) || item.lease !== lease) return;
    const ttl = Number(frame.headers.get("X-Frame-TTL-Ms")) - (performance.now() - started);
    if (!data || ttl <= 0) {
      clearImage(item, waitingMessage(item.device));
      return;
    }
    clearImage(item, "");
    item.url = URL.createObjectURL(data);
    item.image.src = item.url;
    item.image.hidden = false;
    item.placeholder.hidden = true;
    item.imageTimer = setTimeout(() => clearImage(item, "画面已过期，正在等待更新"), ttl);
  } catch (error) {
    if (!currentPreview(item)) return;
    if (error.status === 401) {
      handleError(error);
      return;
    }
    if (error.status === 404) release(item);
    clearImage(item, "画面暂不可用，正在重试");
  } finally {
    item.busy = false;
  }
}

function showLiveVideo(item, path, lease) {
  if (item.stopVideo) return;
  if (typeof VideoDecoder !== "function") {
    item.unsupported = true;
    release(item);
    clearImage(item, "实时预览需要支持 WebCodecs 的浏览器，请使用最新版 Chrome 或 Edge");
    return;
  }
  clearImage(item, waitingMessage(item.device));
  item.stopVideo = openLivePreview(api + path + "/video", item.canvas, () => {
    if (!currentPreview(item) || item.lease !== lease) return;
    item.canvas.hidden = false;
    item.placeholder.hidden = true;
  }, message => {
    if (!currentPreview(item) || item.lease !== lease) return;
    item.stopVideo = null;
    item.canvas.hidden = true;
    clearImage(item, message || waitingMessage(item.device));
  });
}

async function loadAdmin() {
  const currentUser = user;
  const [hosts, viewers] = await Promise.all([
    request("/admin/hosts").then((result) => result.json()),
    request("/admin/users").then((result) => result.json()),
  ]);
  if (currentUser !== user || tab !== "admin") return;
  table(byId("hosts"), ["主机", "状态", "最近在线", "操作"], hosts.map((host) => {
    const controls = element("span");
    controls.append(action(host.enabled ? "换发令牌" : "启用令牌", "quiet", async () => {
      if (host.enabled && !window.confirm("换发后，旧令牌会立即失效。继续？")) return;
      showToken(await (await request("/admin/hosts/" + host.id + "/rotate", {method: "POST"})).json());
      await loadAdmin();
    }));
    if (host.enabled) controls.append(action("撤销", "quiet danger", async () => {
      if (!window.confirm("撤销令牌后，这台 Windows 主机将停止接入。继续？")) return;
      await request("/admin/hosts/" + host.id + "/token", {method: "DELETE"});
      await loadAdmin();
    }));
    const status = !host.enabled ? "已撤销" : !host.online ? "离线" : host.discovery_ok ? "在线" : "发现失败";
    return [host.name, badge(status, status === "在线" ? "ok" : status === "发现失败" ? "warn" : ""), timeLabel(host.last_seen), controls];
  }), "还没有登记 Windows 主机");
  tenants = viewers.filter((viewer) => viewer.role === "tenant" && viewer.enabled);
  table(byId("users"), ["账号", "类型", "状态", "操作"], viewers.filter((viewer) => viewer.role !== "admin").map((viewer) => {
    const controls = element("span");
    if (viewer.role === "viewer") controls.append(action("实例授权", "quiet", async () => {
      selectedViewer = viewer;
      grantPage = 1;
      byId("grantsPanel").hidden = false;
      byId("grantsHeading").textContent = "实例授权 · " + viewer.username;
      await loadGrants();
      byId("grantsPanel").scrollIntoView({block: "nearest"});
    }));
    controls.append(action(viewer.enabled ? "停用" : "启用", viewer.enabled ? "quiet danger" : "quiet", async () => {
      if (viewer.enabled && !window.confirm("停用后，该账号的观看会话将立即结束。继续？")) return;
      await request("/admin/users/" + viewer.id + "/enabled", {method: "PUT", body: {enabled: !viewer.enabled}});
      await loadAdmin();
    }));
    return [viewer.username, viewer.role === "tenant" ? "租户" : "观看者",
      badge(viewer.enabled ? "启用" : "已停用", viewer.enabled ? "ok" : ""), controls];
  }), "还没有观看或租户账号");
  await loadRentalPool();
}

async function loadGrants() {
  if (!selectedViewer) return;
  const viewer = selectedViewer;
  const version = ++grantVersion;
  const [grants, data] = await Promise.all([
    request("/admin/users/" + viewer.id + "/grants").then((response) => response.json()),
    request("/instances?page=" + grantPage + "&size=" + pageSize).then((response) => response.json()),
  ]);
  if (viewer !== selectedViewer || tab !== "admin" || version !== grantVersion) return;
  const authorized = new Set(grants);
  const pages = Math.max(1, Math.ceil(data.total / pageSize));
  if (grantPage > pages) {
    grantPage = pages;
    return loadGrants();
  }
  byId("grantPageLabel").textContent = grantPage + " / " + pages;
  byId("grantPrevious").disabled = grantPage <= 1;
  byId("grantNext").disabled = grantPage >= pages;
  table(byId("grantTable"), ["实例", "主机", "编号", "授权状态", "操作"], data.items.map((item) => {
    const granted = authorized.has(item.id);
    if (item.pooled && !granted) return [item.name, item.host_name, item.vm_index, "通过租约分配", "—"];
    const status = item.pooled ? "原授权已暂停" : granted ? "已授权" : "未授权";
    return [item.name, item.host_name, item.vm_index, status,
      action(granted ? "撤销授权" : "授权", granted ? "quiet danger" : "secondary", async () => {
        await request("/admin/users/" + viewer.id + "/grants/" + item.id, {method: granted ? "DELETE" : "PUT"});
        await loadGrants();
      })];
  }), "主机尚未上报实例");
}

function dateTimeLabel(value) {
  return value ? new Date(value).toLocaleString("zh-CN", {hour12: false}) : "—";
}

function choices(field, placeholder, options) {
  const previous = field.value;
  const signature = JSON.stringify(options);
  if (field.dataset.options === signature) return;
  field.replaceChildren(new Option(placeholder, ""), ...options.map(([id, name]) => new Option(name, id)));
  field.dataset.options = signature;
  if (options.some(([id]) => id === previous)) field.value = previous;
}

function deviceChoice(device) {
  return [device.id, device.host_name + " / #" + device.vm_index + " " + device.name];
}

async function loadRentalPool() {
  if (user?.role !== "admin" || tab !== "admin") return;
  const currentUser = user;
  const version = ++poolVersion;
  const devices = await (await request("/admin/rental-pool")).json();
  if (currentUser !== user || tab !== "admin" || version !== poolVersion) return;
  const enrollForm = byId("enrollForm");
  const issueForm = byId("issueRentalForm");
  choices(enrollForm.elements.instance_id, "选择要加入的实例",
    devices.filter((device) => device.state === "unlisted").map(deviceChoice));
  choices(issueForm.elements.instance_id, "选择空闲实例",
    devices.filter((device) => device.state === "available" && device.ready).map(deviceChoice));
  choices(issueForm.elements.tenant_id, "选择租户", tenants.map((tenant) => [tenant.id, tenant.username]));
  const pooled = devices.filter((device) => device.state !== "unlisted");
  const signature = JSON.stringify(pooled);
  if (signature === poolSignature) return;
  poolSignature = signature;
  const labels = {cleaning: "待清理", available: "空闲", leased: "已出租"};
  table(byId("rentalPoolTable"), ["实例", "主机", "编号", "状态", "租户", "到期时间", "操作"],
    pooled.map((device) => {
      let control = "—";
      if (device.state === "cleaning") {
        control = action("确认清理并回池", "secondary", async () => {
          if (!window.confirm("确认这台实例已经清理并恢复到可交付状态？")) return;
          await request("/admin/rental-pool/" + device.id + "/confirm-cleanup", {method: "POST", body: {cleaned: true}});
          await loadRentalPool();
        });
        control.disabled = !device.ready;
      } else if (device.rental_id) {
        control = element("span");
        control.append(action("修改到期时间", "secondary", () => showDeadlineEditor(device)),
          action("结束租约", "quiet danger", async () => {
            if (!window.confirm("结束后租户将立即失去访问权限。确认结束？")) return;
            await request("/rentals/" + device.rental_id + "/return", {method: "POST"});
            await loadRentalPool();
          }));
      }
      const label = labels[device.state] || device.state;
      return [device.name, device.host_name, device.vm_index,
        badge(label + (device.ready ? "" : " · ADB 不可用"), device.ready && device.state === "available" ? "ok" : "warn"),
        device.tenant, dateTimeLabel(device.ends_at), control];
    }), "还没有入池实例");
}

function showDeadlineEditor(device) {
  const date = new Date(device.ends_at);
  const localDate = new Date(date.getTime() - date.getTimezoneOffset() * 60000);
  const dialog = byId("editDeadlineDialog");
  const form = byId("editDeadlineForm");
  form.elements.rental_id.value = device.rental_id;
  form.elements.ends_at.value = localDate.toISOString().slice(0, 19);
  byId("editDeadlineTarget").textContent = "#" + device.vm_index + " " + device.name + " · " + device.tenant;
  if (!dialog.open) dialog.showModal();
}

function renderMyRentals(rentals) {
  const signature = JSON.stringify(rentals);
  if (signature === rentalSignature) return;
  rentalSignature = signature;
  table(byId("myRentalsTable"), ["实例", "编号", "开始时间", "到期时间", "操作"], rentals.map((rental) => [
    rental.instance_name, rental.vm_index, dateTimeLabel(rental.starts_at), dateTimeLabel(rental.ends_at),
    action("归还实例", "quiet danger", async () => {
      if (!window.confirm("归还后将立即结束该实例的预览。确认归还？")) return;
      await request("/rentals/" + rental.id + "/return", {method: "POST"});
      if (previews.has(rental.instance_id)) closePreview(rental.instance_id);
      else await loadDevices();
    }),
  ]), "目前没有生效租约");
}

function showToken(result) {
  byId("hostToken").value = result.token;
  const dialog = byId("tokenDialog");
  if (!dialog.open) dialog.showModal();
}

function submit(id, handler) {
  byId(id).addEventListener("submit", (event) => {
    event.preventDefault();
    const form = event.currentTarget;
    const values = Object.fromEntries(new FormData(form));
    runAction(form.querySelector("button"), () => handler(form, values));
  });
}

submit("loginForm", async (form, body) => {
  byId("loginError").hidden = true;
  try {
    const response = await request("/login", {method: "POST", body});
    form.reset();
    showNotice("");
    showSession(await response.json());
  } catch (error) {
    byId("loginError").textContent = error.message;
    byId("loginError").hidden = false;
  }
});
submit("hostForm", async (form, body) => {
  showToken(await (await request("/admin/hosts", {method: "POST", body})).json());
  form.reset();
  await loadAdmin();
});
submit("viewerForm", async (form, body) => {
  await request("/admin/users", {method: "POST", body});
  form.reset();
  await loadAdmin();
});
submit("enrollForm", async (form, body) => {
  if (!window.confirm("加入实例池后，该实例将进入待清理，原观看授权暂停。确认加入？")) return;
  await request("/admin/rental-pool/" + body.instance_id + "/enroll", {method: "POST"});
  form.reset();
  await loadRentalPool();
});
submit("issueRentalForm", async (form, body) => {
  const ends = new Date(body.ends_at);
  if (!Number.isFinite(ends.getTime()) || ends.getTime() <= Date.now()) throw new Error("到期时间必须在将来");
  await request("/admin/rentals", {method: "POST", body: {...body, ends_at: ends.toISOString()}});
  form.reset();
  await loadRentalPool();
});
submit("editDeadlineForm", async (form, body) => {
  const ends = new Date(body.ends_at);
  if (!Number.isFinite(ends.getTime()) || ends.getTime() <= Date.now()) throw new Error("到期时间必须在将来");
  await request("/admin/rentals/" + body.rental_id + "/ends-at",
    {method: "PUT", body: {ends_at: ends.toISOString()}});
  byId("editDeadlineDialog").close();
  showNotice("租约到期时间已更新");
  await loadRentalPool();
});
byId("cancelDeadline").addEventListener("click", () => byId("editDeadlineDialog").close());
byId("editDeadlineDialog").addEventListener("close", () => {
  byId("editDeadlineForm").reset();
  byId("editDeadlineTarget").textContent = "";
});
byId("reloadRentalPool").addEventListener("click", () => loadRentalPool().catch(handleError));
byId("devicesTab").addEventListener("click", () => switchTab("devices"));
byId("adminTab").addEventListener("click", () => switchTab("admin"));
byId("logout").addEventListener("click", (event) => runAction(event.currentTarget, async () => {
  await request("/logout", {method: "POST"});
  showNotice("");
  showSession(null);
}));
byId("reload").addEventListener("click", () => loadDevices().catch(handleError));
byId("closeAll").addEventListener("click", () => {
  closeAll();
  loadDevices().catch(handleError);
});
byId("filters").addEventListener("change", () => {
  page = 1;
  loadDevices().catch(handleError);
});
byId("filters").addEventListener("submit", (event) => event.preventDefault());
byId("previousPage").addEventListener("click", () => { page--; loadDevices().catch(handleError); });
byId("nextPage").addEventListener("click", () => { page++; loadDevices().catch(handleError); });
byId("grantPrevious").addEventListener("click", () => { grantPage--; loadGrants().catch(handleError); });
byId("grantNext").addEventListener("click", () => { grantPage++; loadGrants().catch(handleError); });
byId("hideGrants").addEventListener("click", () => {
  selectedViewer = null;
  byId("grantsPanel").hidden = true;
});
byId("tokenDialog").addEventListener("close", () => { byId("hostToken").value = ""; });
byId("copyToken").addEventListener("click", async () => {
  try {
    await navigator.clipboard.writeText(byId("hostToken").value);
    byId("copyToken").textContent = "已复制";
  } catch {
    byId("hostToken").select();
  }
});
byId("tokenDialog").addEventListener("close", () => { byId("copyToken").textContent = "复制"; });

document.addEventListener("visibilitychange", () => {
  for (const item of previews.values()) {
    if (document.hidden) {
      clearImage(item, "正在等待画面");
      release(item);
    } else refreshPreview(item);
  }
  if (!document.hidden) loadDevices().catch(handleError);
});
window.addEventListener("pagehide", () => {
  for (const item of previews.values()) release(item);
});
setInterval(() => {
  if (document.hidden || !user) return;
  const refresh = tab === "admin" ? loadRentalPool : loadDevices;
  refresh().catch(handleError);
}, 5000);
setInterval(() => {
  if (!document.hidden && user) for (const item of previews.values()) refreshPreview(item);
}, 2500);

request("/session").then((response) => response.json()).then(showSession).catch((error) => {
  showSession(null);
  if (error.status !== 401) handleError(error);
});
