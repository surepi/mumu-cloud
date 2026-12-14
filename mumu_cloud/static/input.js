"use strict";

function addPreviewInput(item) {
  const canvas = item.canvas;
  const bar = element("form", null, "preview-input");
  bar.hidden = true;
  async function send(event) {
    if (!item.lease || !item.device.input_control || canvas.hidden || !currentPreview(item)) return;
    await request("/previews/" + item.lease + "/input", {method: "POST", body: event});
  }
  const text = element("input");
  text.type = "text";
  text.placeholder = "输入文字";
  text.setAttribute("aria-label", "输入到模拟器");
  text.maxLength = 60;
  text.autocomplete = "off";
  const enter = element("button", "发送", "quiet");
  enter.type = "submit";
  bar.append(action("返回", "quiet", () => send({kind: "back"})),
    action("主页", "quiet", () => send({kind: "home"})), text, enter);
  bar.addEventListener("submit", async event => {
    event.preventDefault();
    if (!text.value.trim() || enter.disabled) return;
    enter.disabled = true;
    try {
      await send({kind: "text", text: text.value});
      text.value = "";
    } catch (error) {
      handleError(error);
    } finally {
      enter.disabled = false;
    }
  });

  function point(event, clamp) {
    const box = canvas.getBoundingClientRect();
    const width = canvas.width, height = canvas.height;
    const scale = Math.min(box.width / width, box.height / height);
    if (!scale) return null;
    const x = Math.floor((event.clientX - box.left - (box.width - width * scale) / 2) / scale);
    const y = Math.floor((event.clientY - box.top - (box.height - height * scale) / 2) / scale);
    if (!clamp && (x < 0 || y < 0 || x >= width || y >= height)) return null;
    return {width, height, x: Math.min(width - 1, Math.max(0, x)), y: Math.min(height - 1, Math.max(0, y))};
  }
  let gesture = null;
  canvas.addEventListener("pointerdown", event => {
    if (bar.hidden || !event.isPrimary || event.button !== 0) return;
    const start = point(event, false);
    if (!start) return;
    gesture = {id: event.pointerId, at: start};
    canvas.setPointerCapture(event.pointerId);
  });
  canvas.addEventListener("pointerup", event => {
    if (gesture?.id !== event.pointerId) return;
    const start = gesture.at;
    gesture = null;
    const end = point(event, true);
    if (!end || start.width !== end.width || start.height !== end.height) return;
    const moved = Math.hypot(end.x - start.x, end.y - start.y) >= Math.max(4, Math.min(start.width, start.height) * 0.025);
    const input = moved ? {kind: "swipe", ...start, x2: end.x, y2: end.y} : {kind: "tap", ...start};
    send(input).catch(handleError);
  });
  canvas.addEventListener("pointercancel", () => { gesture = null; });
  return bar;
}
