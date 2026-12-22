(function () {
  "use strict";
  var el = PIM.el, t = PIM.t, node = PIM.node, notice = PIM.notice, bridge = PIM.bridge;
  var MAX_AXES = 3;
  var MAX_ROWS = 200;
  // chosen: axis name -> list of values. edits and problems: row id -> data.
  var state = { data: null, chosen: {}, columns: {}, edits: {}, problems: {}, skipped: {}, busy: false };

  function own(object, name) { return Object.prototype.hasOwnProperty.call(object, name); }
  function shown(value) { return value === null || value === undefined ? "" : String(value); }

  // ---- Product ----

  function load(id) {
    notice("");
    return PIM.request("product?id=" + encodeURIComponent(id)).then(function (data) {
      var same = state.data && state.data.product.id === data.product.id;
      state.data = data;
      state.edits = {};
      state.problems = {};
      if (!same) state.skipped = {};
      if (!same) suggest();
      render();
    }).catch(function (error) {
      state.data = null;
      render();
      notice(error.message, "error");
    });
  }

  // suggest starts with the axes and fields that the variants already use.
  function suggest() {
    state.chosen = {};
    state.columns = {};
    state.data.axes.forEach(function (axis) {
      var used = axis.options.filter(function (option) {
        return state.data.variants.some(function (variant) { return variant.own[axis.name] === option.value; });
      }).map(function (option) { return option.value; });
      if (used.length && Object.keys(state.chosen).length < MAX_AXES) state.chosen[axis.name] = used;
    });
    state.data.fields.forEach(function (field) {
      state.columns[field.name] = field.type === "number" || state.data.variants.some(function (variant) { return own(variant.own, field.name); });
    });
  }

  function activeAxes() {
    return state.data.axes.filter(function (axis) { return own(state.chosen, axis.name); });
  }

  // ---- Combinations ----

  function slug(text) {
    return text.toLowerCase().replace(/ä/g, "ae").replace(/ö/g, "oe").replace(/ü/g, "ue").replace(/ß/g, "ss")
      .normalize("NFD").replace(/[\u0300-\u036f]/g, "").replace(/[^a-z0-9]+/g, "-").replace(/^-|-$/g, "");
  }

  function combinations(axes) {
    if (!axes.length || axes.some(function (axis) { return !state.chosen[axis.name].length; })) return [];
    return axes.reduce(function (list, axis) {
      var next = [];
      list.forEach(function (values) {
        // One more than allowed is enough to notice too many.
        state.chosen[axis.name].forEach(function (value) {
          if (next.length > MAX_ROWS) return;
          var copy = Object.assign({}, values);
          copy[axis.name] = value;
          next.push(copy);
        });
      });
      return next;
    }, [{}]);
  }

  // rows lists the variants of every combination, then all others.
  function rows(axes) {
    var list = [];
    var used = {};
    combinations(axes).forEach(function (values) {
      var found = state.data.variants.filter(function (variant) {
        return axes.every(function (axis) { return variant.values[axis.name] === values[axis.name]; });
      });
      found.forEach(function (variant) { used[variant.id] = true; list.push({ id: "v" + variant.id, variant: variant, values: variant.values }); });
      if (!found.length) {
        var suffix = axes.map(function (axis) { return values[axis.name]; });
        list.push({ id: "n" + JSON.stringify(suffix), values: values, key: [state.data.product.key].concat(suffix.map(slug)).filter(Boolean).join("-") });
      }
    });
    state.data.variants.forEach(function (variant) {
      if (!used[variant.id]) list.push({ id: "v" + variant.id, variant: variant, values: variant.values });
    });
    return list;
  }

  function edit(row, name, value) {
    state.edits[row.id] = state.edits[row.id] || {};
    if (value === null) delete state.edits[row.id][name]; else state.edits[row.id][name] = value;
    delete state.problems[row.id];
    renderActions();
  }

  // changes returns what has to be saved. A number stays a text when it is
  // not one, so that the server names the problem.
  function changes() {
    var axes = activeAxes();
    var list = [];
    rows(axes).forEach(function (row) {
      var edits = state.edits[row.id] || {};
      var values = {};
      state.data.fields.forEach(function (field) {
        if (!state.columns[field.name] || !own(edits, field.name)) return;
        var number = Number(edits[field.name].replace(",", "."));
        values[field.name] = field.type === "number" && !isNaN(number) ? number : edits[field.name];
      });
      if (row.variant) {
        if (Object.keys(values).length) list.push({ row: row.id, send: { id: row.variant.id, values: values } });
      } else if (!state.skipped[row.id]) {
        list.push({ row: row.id, send: { key: own(edits, "") ? edits[""] : row.key, values: Object.assign({}, row.values, values) } });
      }
    });
    return list;
  }

  // ---- Page ----

  function render() {
    var data = state.data;
    el("product").textContent = data ? data.product.path : t("No product chosen");
    var usable = Boolean(data && data.inheritance && data.axes.length);
    el("inheritance").hidden = !data || data.inheritance;
    el("no-axes").hidden = !data || !data.inheritance || data.axes.length > 0;
    el("axes-card").hidden = !usable;
    el("matrix-card").hidden = !usable;
    if (!usable) return;
    renderAxes();
    renderMatrix();
  }

  function checkbox(text, checked, disabled, change) {
    var input = node("input", { type: "checkbox" });
    input.checked = checked;
    input.disabled = disabled;
    input.addEventListener("change", function () { change(input.checked); });
    return node("label", { "class": "checkbox" }, [input, document.createTextNode(" " + text)]);
  }

  function renderAxes() {
    var box = el("axes");
    box.replaceChildren();
    var full = activeAxes().length >= MAX_AXES;
    state.data.axes.forEach(function (axis) {
      var active = own(state.chosen, axis.name);
      var group = node("div", { "class": "pim-axis", role: "group", "aria-label": axis.title }, [
        checkbox(axis.title, active, state.busy || (full && !active), function (on) {
          if (on) state.chosen[axis.name] = []; else delete state.chosen[axis.name];
          renderAxes();
          renderMatrix();
        }),
      ]);
      if (active) {
        group.appendChild(node("div", { "class": "pim-options" }, axis.options.map(function (option) {
          return checkbox(option.label, state.chosen[axis.name].indexOf(option.value) >= 0, state.busy, function (on) {
            // Keep the order of the class.
            state.chosen[axis.name] = axis.options.map(function (item) { return item.value; }).filter(function (value) {
              return value === option.value ? on : state.chosen[axis.name].indexOf(value) >= 0;
            });
            renderMatrix();
          });
        })));
      }
      box.appendChild(group);
    });
    var columns = el("columns");
    columns.replaceChildren();
    el("columns-field").hidden = !state.data.fields.length;
    state.data.fields.forEach(function (field) {
      columns.appendChild(checkbox(field.title, Boolean(state.columns[field.name]), state.busy, function (on) {
        state.columns[field.name] = on;
        renderMatrix();
      }));
    });
  }

  function renderMatrix() {
    var axes = activeAxes();
    var fields = state.data.fields.filter(function (field) { return state.columns[field.name]; });
    var tooMany = combinations(axes).length > MAX_ROWS;
    var list = tooMany ? [] : rows(axes);
    el("too-many").hidden = !tooMany;
    el("empty").hidden = tooMany || list.length > 0;
    el("table").hidden = !list.length;
    el("head").replaceChildren(node("tr", {}, [node("th", { text: t("Status") })].concat(
      axes.map(function (axis) { return node("th", { text: axis.title }); }), [node("th", { text: t("Key") })],
      fields.map(function (field) { return node("th", { text: field.title }); }))));
    el("rows").replaceChildren.apply(el("rows"), list.map(function (row) { return matrixRow(row, axes, fields); }));
    state.tooMany = tooMany;
    renderActions();
  }

  function matrixRow(row, axes, fields) {
    var variant = row.variant;
    var edits = state.edits[row.id] || {};
    var status = node("td");
    if (variant) {
      status.appendChild(node("span", { "class": "studio-pill " + (variant.published ? "is-success" : ""), text: variant.published ? t("Published") : t("Draft") }));
    } else {
      status.appendChild(checkbox(t("Create"), !state.skipped[row.id], state.busy, function (on) { state.skipped[row.id] = !on; renderMatrix(); }));
    }
    var cells = [status].concat(axes.map(function (axis) {
      var option = axis.options.find(function (item) { return item.value === row.values[axis.name]; });
      return node("td", { text: option ? option.label : shown(row.values[axis.name]) || "–" });
    }));
    var off = state.busy || (variant ? variant.locked : Boolean(state.skipped[row.id]));
    if (variant) {
      cells.push(node("td", {}, [node("button", { type: "button", "class": "ghost is-small", text: variant.key, title: t("Open variant"), click: function () { PIM.openObject(variant.id); } })]));
    } else {
      cells.push(node("td", {}, [input(t("Key"), own(edits, "") ? edits[""] : row.key, "", off, function (value) { edit(row, "", value); })]));
    }
    fields.forEach(function (field) {
      var stored = variant && own(variant.own, field.name) ? shown(variant.own[field.name]) : "";
      var control = input(field.title, own(edits, field.name) ? edits[field.name] : stored, shown(state.data.product.values[field.name]), off, function (value) {
        // An empty field keeps what is stored.
        if (value.trim() === "" || value === stored) { edit(row, field.name, null); if (value.trim() === "") control.value = stored; } else edit(row, field.name, value.trim());
      });
      if (field.type === "number") control.inputMode = "decimal";
      cells.push(node("td", {}, [control]));
    });
    var problems = state.problems[row.id];
    if (problems) {
      cells[0].appendChild(node("ul", { "class": "pim-problems" }, problems.map(function (problem) {
        var known = state.data.axes.concat(state.data.fields).find(function (field) { return field.name === problem.field; });
        return node("li", { text: (problem.field ? (known ? known.title : problem.field) + ": " : "") + problem.message });
      })));
    }
    return node("tr", problems ? { "class": "is-invalid" } : {}, cells);
  }

  function input(name, value, placeholder, disabled, change) {
    var control = node("input", { type: "text", "aria-label": name, placeholder: placeholder, autocomplete: "off", spellcheck: "false" });
    control.value = value;
    control.disabled = disabled;
    control.addEventListener("change", function () { change(control.value); });
    return control;
  }

  function renderActions() {
    var list = state.tooMany ? [] : changes();
    var created = list.filter(function (item) { return !item.send.id; }).length;
    el("summary").textContent = t("New: %d, changed: %d", created, list.length - created);
    el("save").disabled = state.busy || !list.length || list.length > MAX_ROWS;
    el("publish").disabled = state.busy;
    el("pick").disabled = state.busy;
  }

  function setBusy(busy) {
    state.busy = busy;
    renderAxes();
    renderMatrix();
  }

  function save() {
    var list = changes();
    var publish = el("publish").checked;
    var id = state.data.product.id;
    var body = { product_id: id, publish: publish, dry_run: true, variants: list.map(function (item) { return item.send; }) };
    notice("");
    state.problems = {};
    setBusy(true);
    PIM.post("variants", body).then(function (answer) {
      if (failed(list, answer)) return null;
      var question = publish ? t("Variants to save and publish: %d", list.length) : t("Variants to save: %d", list.length);
      return bridge("confirm", { message: question, title: t("Save variants"), confirm_label: t("Save") }).then(function (yes) {
        if (!yes) return null;
        body.dry_run = false;
        return PIM.post("variants", body).then(function (result) {
          var problems = result.results.filter(function (row) { return row.status === "error"; });
          bridge("refresh", {}, 5000).catch(function () {});
          // The data changed after the check: show what is stored now.
          return load(id).then(function () {
            var text = t("Variants saved: %d", list.length - problems.length);
            if (problems.length) text += " " + t("Rows with a problem: %d", problems.length) + " " + problems[0].problems[0].message;
            notice(text, problems.length ? "error" : "success");
          });
        });
      });
    }).catch(function (error) { notice(error.message, "error"); }).then(function () { if (state.data) setBusy(false); else state.busy = false; });
  }

  // failed keeps the problems of the rows and tells whether there are any.
  function failed(list, answer) {
    answer.results.forEach(function (result) { if (result.status === "error") state.problems[list[result.row].row] = result.problems; });
    var count = Object.keys(state.problems).length;
    if (count) notice(t("Rows with a problem: %d", count), "error");
    return count > 0;
  }

  el("pick").addEventListener("click", function () {
    bridge("select", { kinds: ["object"] }).then(function (picked) { if (picked) load(picked.id); }).catch(function () {});
  });
  el("save").addEventListener("click", save);
  PIM.ready().then(render).catch(function (error) { notice(error.message, "error"); });
})();
