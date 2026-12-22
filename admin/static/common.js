// Helpers shared by the pages of this bundle.
window.PIM = (function () {
  "use strict";
  var API = "/admin/plugins/pim/api/";
  var texts = JSON.parse(document.getElementById("pim-texts").textContent);
  var csrf = "";

  function el(id) { return document.getElementById(id); }

  // t translates a text, further arguments fill its %s and %d.
  function t(text) {
    var args = Array.prototype.slice.call(arguments, 1);
    return (texts[text] || text).replace(/%[sd]/g, function () { return String(args.shift()); });
  }

  function node(tag, options, children) {
    var element = document.createElement(tag);
    Object.keys(options || {}).forEach(function (key) {
      if (key === "text") element.textContent = options.text;
      else if (key === "class") element.className = options["class"];
      else if (key === "click") element.addEventListener("click", options.click);
      else element.setAttribute(key, options[key]);
    });
    (children || []).forEach(function (child) { element.appendChild(child); });
    return element;
  }

  function notice(text, kind) {
    var box = el("notice");
    box.textContent = text || "";
    box.className = "plugin-notice is-" + (kind || "info");
    box.hidden = !text;
    if (text) box.scrollIntoView({ block: "nearest" });
  }

  // bridge calls a service of the Studio around this frame.
  function bridge(action, payload, timeout) {
    return new Promise(function (resolve, reject) {
      if (window.parent === window) { reject(new Error("no studio")); return; }
      var nonce = Date.now() + "-" + Math.random().toString(36).slice(2);
      function onReply(event) {
        var data = event.data;
        if (event.origin !== window.location.origin || !data || data["tonkago-bridge"] !== true || data.reply !== nonce) return;
        window.removeEventListener("message", onReply);
        if (data.ok) resolve(data.payload); else reject(new Error(data.message));
      }
      window.addEventListener("message", onReply);
      window.parent.postMessage({ "tonkago-bridge": true, version: 1, action: action, nonce: nonce, payload: payload }, window.location.origin);
      if (timeout) window.setTimeout(function () { window.removeEventListener("message", onReply); reject(new Error("timeout")); }, timeout);
    });
  }

  // send returns the response or throws the message of the server.
  function send(path, options) {
    options = Object.assign({ credentials: "same-origin" }, options);
    options.headers = Object.assign({ "X-CSRF-Token": csrf }, options.headers);
    return fetch(API + path, options).then(function (response) {
      if (response.ok) return response;
      return response.json().catch(function () { return {}; }).then(function (body) {
        throw new Error(typeof body.error === "string" ? body.error : t("The server could not finish the request."));
      });
    });
  }

  function request(path, options) { return send(path, options).then(function (response) { return response.json(); }); }

  function file(path) { return send(path).then(function (response) { return response.blob(); }); }

  function post(path, body) {
    return request(path, { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify(body) });
  }

  // ready reads the CSRF token of the session.
  function ready() {
    return fetch("/admin/api/v1/auth/me", { credentials: "same-origin" })
      .then(function (response) { return response.json(); })
      .then(function (me) { csrf = me.csrf_token || ""; });
  }

  function openObject(id) { bridge("open", { kind: "object", id: id }, 5000).catch(function () {}); }

  return { el: el, t: t, node: node, notice: notice, bridge: bridge, request: request, file: file, post: post, ready: ready, openObject: openObject };
})();
