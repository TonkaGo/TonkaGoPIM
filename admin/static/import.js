(function () {
  "use strict";
  var API = "/admin/plugins/pim/api/";
  var BATCH = 100;
  var PAGE = 200;
  var texts = JSON.parse(document.getElementById("pim-texts").textContent);
  var state = { classes: [], languages: [], file: null, table: null, results: [], accepted: null, filter: "", shown: PAGE, running: null, csrf: "", match: "" };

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

  function request(path, options) {
    options = Object.assign({ credentials: "same-origin" }, options);
    options.headers = Object.assign({ "X-CSRF-Token": state.csrf }, options.headers);
    return fetch(API + path, options).then(function (response) {
      return response.json().catch(function () { return {}; }).then(function (body) {
        if (!response.ok) throw new Error(typeof body.error === "string" ? body.error : t("The server could not finish the request."));
        return body;
      });
    });
  }

  function currentClass() {
    return state.classes.find(function (item) { return String(item.id) === el("class").value; });
  }

  // ---- File ----

  function loadFile(sheet) {
    var file = state.file;
    if (!file) return;
    notice("");
    clearResults();
    state.table = null;
    render();
    el("file-summary").hidden = false;
    el("file-summary").textContent = t("Reading the file …");
    request("read?name=" + encodeURIComponent(file.name) + "&sheet=" + encodeURIComponent(sheet || ""), {
      method: "POST", body: file, headers: { "Content-Type": "application/octet-stream" },
    }).then(function (table) {
      if (state.file !== file) return;
      state.table = table;
      el("file-summary").textContent = t("Rows: %d, columns: %d", table.rows.length, table.columns.length);
      fillSelect(el("sheet"), (table.sheets || []).map(function (name) { return [name, name]; }), table.sheet);
      el("decimal").value = guessDecimal(table);
      render();
    }).catch(function (error) {
      if (state.file !== file) return;
      el("file-summary").hidden = true;
      notice(error.message, "error");
    });
  }

  function guessDecimal(table) {
    var comma = 0;
    var point = 0;
    table.rows.slice(0, 200).forEach(function (row) {
      row.cells.forEach(function (cell) {
        if (/^-?[\d.' ]*\d,\d{1,2}$/.test(cell)) comma += 1;
        else if (/^-?[\d,' ]*\d\.\d{1,2}$/.test(cell)) point += 1;
      });
    });
    return table.source === "csv" && comma > point ? "," : ".";
  }

  function fillSelect(select, options, value) {
    select.replaceChildren();
    options.forEach(function (option) { select.appendChild(node("option", { value: option[0], text: option[1] })); });
    if (value !== undefined) select.value = value;
  }

  // ---- Columns ----

  function targets() {
    var list = [
      ["", t("Do not import")], ["key", t("Key")], ["parent", t("Folder")], ["id", t("Object ID")], ["published", t("Publish (yes or no)")],
    ];
    currentClass().fields.forEach(function (field) {
      var title = field.title + (field.required ? " *" : "");
      if (field.localized) state.languages.forEach(function (language) { list.push(["field:" + field.name + ":" + language, title + " (" + language + ")"]); });
      else list.push(["field:" + field.name, title]);
    });
    return list;
  }

  function plain(text) { return text.toLowerCase().normalize("NFD").replace(/[\u0300-\u036f]/g, "").replace(/[^a-z0-9]/g, ""); }

  // suggestions maps the spellings of a column name to its target.
  function suggestions() {
    var names = {
      key: "key", schluessel: "key", schlussel: "key", id: "id", parent: "parent", parentpath: "parent", folder: "parent", ordner: "parent",
      published: "published", publiziert: "published", veroffentlicht: "published",
    };
    currentClass().fields.forEach(function (field) {
      [field.title, field.name].forEach(function (name) {
        var base = plain(name);
        if (!field.localized) { names[base] = "field:" + field.name; return; }
        state.languages.forEach(function (language, index) {
          names[base + plain(language)] = "field:" + field.name + ":" + language;
          if (index === 0) names[base] = "field:" + field.name + ":" + language;
        });
      });
    });
    return names;
  }

  function renderMapping() {
    var options = targets();
    var known = suggestions();
    var used = {};
    var body = el("mapping");
    body.replaceChildren();
    state.table.columns.forEach(function (name, index) {
      var select = node("select", { "aria-label": t("Target of column %s", name || index + 1) });
      fillSelect(select, options);
      var guess = Object.prototype.hasOwnProperty.call(known, plain(name)) ? known[plain(name)] : "";
      if (guess && !used[guess]) { select.value = guess; used[guess] = true; }
      select.addEventListener("change", function () { clearResults(); renderMatch(); });
      var sample = state.table.rows.find(function (row) { return row.cells[index].trim() !== ""; });
      body.appendChild(node("tr", {}, [
        node("td", { text: name || t("Column %d", index + 1) }),
        node("td", {}, [node("div", { "class": "pim-example muted", text: sample ? sample.cells[index].slice(0, 200) : "–" })]),
        node("td", {}, [select]),
      ]));
    });
  }

  function mapping() {
    return Array.prototype.map.call(el("mapping").querySelectorAll("select"), function (select) { return select.value; });
  }

  // renderMatch offers what an assigned column can identify, texts such as
  // an article number before numbers such as a price.
  function renderMatch() {
    var assigned = mapping();
    var options = [];
    var fields = currentClass().fields;
    fields.filter(function (field) { return field.type !== "number"; }).concat(fields.filter(function (field) { return field.type === "number"; })).forEach(function (field) {
      if (field.match && assigned.includes("field:" + field.name)) options.push(["field:" + field.name, field.title]);
    });
    if (assigned.includes("key")) options.unshift(["key", t("Folder and key")]);
    if (assigned.includes("id")) options.unshift(["id", t("Object ID")]);
    fillSelect(el("match"), options);
    // A choice of the user stays, a suggestion follows the columns.
    if (options.some(function (option) { return option[0] === state.match; })) el("match").value = state.match;
    el("check").disabled = options.length === 0;
    el("match").disabled = options.length === 0;
    if (options.length === 0) fillSelect(el("match"), [["", t("Assign a key, an ID or a text field first")]]);
  }

  function render() {
    var ready = Boolean(state.table && currentClass());
    el("mapping-card").hidden = !ready;
    el("options-card").hidden = !ready;
    el("sheet-field").hidden = !state.table || (state.table.sheets || []).length < 2;
    if (!ready) return;
    el("decimal-field").hidden = state.table.source !== "csv";
    renderMapping();
    state.match = "";
    renderMatch();
  }

  // ---- Check and import ----

  function clearResults() {
    if (state.running) state.running.cancelled = true;
    state.running = null;
    state.results = [];
    state.accepted = null;
    el("result-card").hidden = true;
  }

  function settings() {
    return {
      class_id: currentClass().id, source: state.table.source, decimal: state.table.source === "csv" ? el("decimal").value : ".",
      date1904: Boolean(state.table.date1904), mode: el("mode").value, match: el("match").value,
      parent: el("parent").value.trim(), publish: el("publish").checked,
      columns: mapping().map(function (value) {
        var parts = value.split(":");
        return parts[0] === "field" ? { target: "field", field: parts[1], language: parts[2] || "" } : { target: value };
      }),
    };
  }

  function setBusy(busy) {
    document.querySelectorAll("#class, #file, #sheet, #mapping select, #options-card input, #options-card select, #options-card button").forEach(function (control) { control.disabled = busy; });
    el("progress").hidden = !busy;
    if (!busy) renderMatch();
  }

  function progress(done, total) {
    var percent = Math.round(done / total * 100);
    el("progress").querySelector("[role=progressbar]").setAttribute("aria-valuenow", percent);
    el("progress").querySelector("span").style.width = percent + "%";
  }

  // process sends the rows in batches, one after the other.
  function process(rows, dryRun) {
    var base = settings();
    var run = { cancelled: false };
    clearResults();
    state.running = run;
    state.filter = "";
    state.shown = PAGE;
    el("result-card").hidden = false;
    el("result-title").textContent = dryRun ? t("Preview") : t("Result");
    el("run").hidden = true;
    notice("");
    setBusy(true);
    progress(0, rows.length);
    renderResults();
    var seen = {};
    function next(start) {
      if (run.cancelled || start >= rows.length) return Promise.resolve();
      var batch = rows.slice(start, start + BATCH);
      return request("import", {
        method: "POST", headers: { "Content-Type": "application/json" },
        body: JSON.stringify(Object.assign({ dry_run: dryRun, rows: batch }, base)),
      }).then(function (body) {
        if (state.running !== run) return;
        body.results.forEach(function (result) {
          if (dryRun) markDuplicate(result, seen);
          state.results.push(result);
        });
        progress(start + batch.length, rows.length);
        renderResults();
        return next(start + BATCH);
      });
    }
    return next(0).then(function () { return null; }, function (error) { return error; }).then(function (error) {
      if (state.running !== run) return;
      state.running = null;
      setBusy(false);
      if (error) notice(error.message, "error");
      if (dryRun) {
        if (!error && !run.cancelled) state.accepted = acceptedRows(rows);
        renderRun();
        if (run.cancelled) notice(t("The check was cancelled."), "info");
        return;
      }
      finished(rows.length, Boolean(error), run.cancelled);
    });
  }

  // markDuplicate refuses the second row that means the same object.
  function markDuplicate(result, seen) {
    if (result.status === "error") return;
    var identities = result.identities || [];
    var first = identities.map(function (identity) { return seen[identity]; }).find(Boolean);
    if (first) {
      result.status = "error";
      result.problems = [{ message: t("Same object as row %d.", first) }];
      return;
    }
    identities.forEach(function (identity) { seen[identity] = result.row; });
  }

  function acceptedRows(rows) {
    var wanted = {};
    state.results.forEach(function (result) { if (result.status === "create" || result.status === "update") wanted[result.row] = true; });
    return rows.filter(function (row) { return wanted[row.number]; });
  }

  function finished(total, failed, cancelled) {
    var done = state.results.filter(function (result) { return result.status === "create" || result.status === "update"; }).length;
    var text = t("%d of %d rows imported.", done, total);
    if (cancelled) text = t("Import cancelled.") + " " + text;
    if (failed) text = el("notice").textContent + " " + text;
    notice(text, failed ? "error" : done === total ? "success" : "warning");
    if (done > 0) bridge("refresh", {}, 5000).catch(function () {});
  }

  var kinds = { create: "is-success", update: "is-primary", unchanged: "", skipped: "", error: "is-danger" };

  function label(status) {
    return { create: t("New"), update: t("Changed"), unchanged: t("Unchanged"), skipped: t("Left out"), error: t("Problem") }[status];
  }

  function renderRun() {
    var button = el("run");
    var count = state.accepted ? state.accepted.length : 0;
    button.hidden = count === 0;
    button.textContent = count === 1 ? t("Import 1 row") : t("Import %d rows", count);
  }

  function renderResults() {
    var counts = {};
    state.results.forEach(function (result) { counts[result.status] = (counts[result.status] || 0) + 1; });
    var bar = el("counts");
    bar.replaceChildren();
    [""].concat(Object.keys(kinds)).forEach(function (status) {
      var count = status ? counts[status] || 0 : state.results.length;
      if (status && !count) return;
      bar.appendChild(node("button", {
        type: "button", "class": "is-small" + (state.filter === status ? " primary" : ""), "aria-pressed": String(state.filter === status),
        text: (status ? label(status) : t("All")) + " " + count,
        click: function () { state.filter = status; state.shown = PAGE; renderResults(); },
      }));
    });
    var titles = {};
    currentClass().fields.forEach(function (field) { titles[field.name] = field.title; });
    var visible = state.results.filter(function (result) { return !state.filter || result.status === state.filter; });
    var body = el("results");
    body.replaceChildren();
    visible.slice(0, state.shown).forEach(function (result) { body.appendChild(resultRow(result, titles)); });
    el("more").hidden = visible.length <= state.shown;
  }

  function resultRow(result, titles) {
    var object = node("td", { text: result.id ? "" : result.path || "–" });
    if (result.id) {
      object.appendChild(node("button", {
        type: "button", "class": "ghost is-small", text: result.path || t("Object %d", result.id),
        click: function () { bridge("open", { kind: "object", id: result.id }, 5000).catch(function () {}); },
      }));
    }
    var details = node("td");
    if (result.problems) {
      details.appendChild(node("ul", {}, result.problems.map(function (problem) {
        return node("li", { text: (problem.field ? (titles[problem.field] || problem.field) + ": " : "") + problem.message });
      })));
    } else {
      details.textContent = (result.changed || []).map(function (name) { return titles[name] || name; }).join(", ");
    }
    return node("tr", {}, [
      node("td", { text: result.row }),
      node("td", {}, [node("span", { "class": "studio-pill " + kinds[result.status], text: label(result.status) })]),
      object, details,
    ]);
  }

  // ---- Events ----

  el("file").addEventListener("change", function () {
    state.file = el("file").files[0] || null;
    if (state.file) { loadFile(); return; }
    state.table = null;
    clearResults();
    el("file-summary").hidden = true;
    render();
  });
  el("sheet").addEventListener("change", function () { loadFile(el("sheet").value); });
  el("class").addEventListener("change", function () { clearResults(); render(); });
  el("match").addEventListener("change", function () { state.match = el("match").value; });
  ["match", "mode", "decimal", "parent", "publish"].forEach(function (id) { el(id).addEventListener("change", clearResults); });
  el("pick-parent").addEventListener("click", function () {
    bridge("select", { kinds: ["object"] }).then(function (picked) {
      if (picked) { el("parent").value = picked.path; clearResults(); }
    }).catch(function () {});
  });
  el("check").addEventListener("click", function () { process(state.table.rows, true); });
  el("run").addEventListener("click", function () {
    var rows = state.accepted;
    var question = el("publish").checked ? t("Rows to import and publish: %d", rows.length) : t("Rows to import: %d", rows.length);
    bridge("confirm", { message: question, title: t("Import objects"), confirm_label: t("Import") }).then(function (yes) {
      if (yes && state.accepted === rows) process(rows, false);
    }).catch(function () {});
  });
  el("cancel").addEventListener("click", function () { if (state.running) state.running.cancelled = true; });
  el("more").addEventListener("click", function () { state.shown += PAGE; renderResults(); });

  fetch("/admin/api/v1/auth/me", { credentials: "same-origin" })
    .then(function (response) { return response.json(); })
    .then(function (me) { state.csrf = me.csrf_token || ""; return request("classes"); })
    .then(function (body) {
      state.classes = body.classes;
      state.languages = body.languages;
      fillSelect(el("class"), body.classes.map(function (item) { return [String(item.id), item.name]; }));
      if (!body.classes.length) notice(t("There is no class that you may use."), "info");
      render();
    })
    .catch(function (error) { notice(error.message, "error"); });
})();
