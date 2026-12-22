(function () {
  "use strict";
  var PIM = window.PIM, el = PIM.el, t = PIM.t, node = PIM.node, notice = PIM.notice;
  var state = { channels: [], classes: [], languages: [], editing: null, shown: null, loading: 0 };

  function classOf(id) { return state.classes.find(function (item) { return item.id === id; }); }

  function titleOf(channel, name) {
    var type = classOf(channel.class_id);
    var field = type && type.fields.find(function (item) { return item.name === name; });
    return field ? field.title : name;
  }

  function button(icon, label, click) {
    return node("button", { type: "button", "class": "icon-button", title: label, "aria-label": label, click: click }, [
      node("span", { "class": "material-symbol", "aria-hidden": "true", text: icon })
    ]);
  }

  function checkbox(label, checked, disabled, change) {
    var input = node("input", { type: "checkbox" });
    input.checked = checked;
    input.disabled = disabled;
    input.addEventListener("change", function () { change(input.checked); });
    return node("label", { "class": "checkbox" }, [input, document.createTextNode(" " + label)]);
  }

  function toggle(list, value, on) {
    return on ? (list.includes(value) ? list : list.concat(value)) : list.filter(function (item) { return item !== value; });
  }

  function renderList() {
    el("table").hidden = !state.channels.length;
    el("empty").hidden = state.channels.length > 0;
    el("new").hidden = !state.classes.length;
    el("channels").replaceChildren.apply(el("channels"), state.channels.map(function (channel) {
      var type = classOf(channel.class_id);
      return node("tr", {}, [
        node("td", {}, [node("button", { type: "button", "class": "ghost is-small", text: channel.name, click: function () { show(channel); } })]),
        node("td", { text: type ? type.name : "" }),
        node("td", { text: String(channel.fields.length) }),
        node("td", { text: channel.languages.join(", ") || "–" }),
        node("td", { "class": "pim-row-actions" }, [
          button("edit", t("Edit"), function () { edit(channel); }),
          button("delete", t("Delete"), function () { remove(channel); })
        ])
      ]);
    }));
  }

  function load() {
    return PIM.request("channels").then(function (answer) { state.channels = answer.channels; renderList(); });
  }

  function edit(channel) {
    notice("");
    el("report-card").hidden = true;
    state.shown = null;
    state.editing = channel ? JSON.parse(JSON.stringify(channel)) : { id: 0, version: 0, name: "", languages: state.languages.slice() };
    if (!channel) chooseClass(state.classes[0].id);
    el("edit-title").textContent = channel ? channel.name : t("New channel");
    el("name").value = state.editing.name;
    el("class").value = String(state.editing.class_id);
    el("class").disabled = !!channel;
    renderFields();
    el("edit-card").hidden = false;
    el("edit-card").scrollIntoView({ block: "nearest" });
    el("name").focus();
  }

  // chooseClass starts with all fields and the required ones of the class.
  function chooseClass(id) {
    var fields = classOf(id).fields;
    state.editing.class_id = id;
    state.editing.fields = fields.map(function (field) { return field.name; });
    state.editing.required = fields.filter(function (field) { return field.required; }).map(function (field) { return field.name; });
  }

  function renderFields() {
    var draft = state.editing, fields = classOf(draft.class_id).fields;
    var localized = fields.some(function (field) { return field.localized && draft.fields.includes(field.name); });
    el("languages-field").hidden = !localized;
    el("languages").replaceChildren.apply(el("languages"), state.languages.map(function (language) {
      return checkbox(language, draft.languages.includes(language), false, function (on) { draft.languages = toggle(draft.languages, language, on); });
    }));
    el("fields").replaceChildren.apply(el("fields"), fields.map(function (field) {
      var chosen = draft.fields.includes(field.name);
      function box(label, checked, disabled, change) {
        var input = node("input", { type: "checkbox", "aria-label": field.title + ": " + label });
        input.checked = checked;
        input.disabled = disabled;
        input.addEventListener("change", function () { change(input.checked); });
        return node("td", {}, [input]);
      }
      return node("tr", {}, [
        node("td", { text: field.title }),
        box(t("Export"), chosen, false, function (on) {
          draft.fields = toggle(draft.fields, field.name, on);
          if (!on) draft.required = toggle(draft.required, field.name, false);
          renderFields();
        }),
        box(t("Must be filled"), draft.required.includes(field.name), !chosen, function (on) { draft.required = toggle(draft.required, field.name, on); })
      ]);
    }));
  }

  function closeEdit() { state.editing = null; el("edit-card").hidden = true; }

  function save() {
    var draft = state.editing;
    draft.name = el("name").value;
    el("save").disabled = true;
    notice("");
    PIM.post("channels/save", draft).then(function (answer) {
      closeEdit();
      return load().then(function () {
        notice(t("Channel saved."), "success");
        show(state.channels.find(function (item) { return item.id === answer.id; }));
      });
    }).catch(function (error) { notice(error.message, "error"); }).then(function () { el("save").disabled = false; });
  }

  function remove(channel) {
    PIM.bridge("confirm", { title: t("Delete channel"), message: t("Delete the channel %s? The objects stay unchanged.", channel.name), confirm_label: t("Delete") }).then(function (yes) {
      if (!yes) return null;
      return PIM.post("channels/delete", { id: channel.id }).then(function () {
        closeEdit();
        el("report-card").hidden = true;
        state.shown = null;
        notice(t("Channel deleted."), "success");
        return load();
      });
    }).catch(function (error) { notice(error.message, "error"); });
  }

  function show(channel) {
    if (!channel) return;
    var turn = ++state.loading;
    closeEdit();
    state.shown = null;
    el("report-card").hidden = true;
    PIM.request("channels/report?id=" + channel.id).then(function (report) {
      if (turn !== state.loading || state.editing) return;
      state.shown = channel;
      renderReport(channel, report);
      el("report-card").hidden = false;
      el("report-card").scrollIntoView({ block: "nearest" });
    }).catch(function (error) { notice(error.message, "error"); });
  }

  function renderReport(channel, report) {
    el("report-title").textContent = channel.name;
    el("report-summary").textContent = t("%d of %d objects are complete.", report.complete, report.total);
    el("gone").hidden = !report.gone.length;
    el("gone").textContent = t("The class no longer has these fields: %s", report.gone.join(", "));
    el("rates").replaceChildren.apply(el("rates"), report.languages.map(function (rate) {
      var fill = node("span");
      fill.style.width = rate.percent + "%";
      var bar = node("div", { "class": "plugin-progress", role: "progressbar", "aria-valuemin": "0", "aria-valuemax": "100", "aria-valuenow": String(rate.percent), "aria-label": rate.language || t("All languages") }, [fill]);
      return node("div", {}, [node("strong", { text: rate.language || t("All languages") }), bar, node("span", { text: rate.percent + " %" })]);
    }));
    el("gaps").hidden = !report.incomplete.length;
    el("gap-rows").replaceChildren.apply(el("gap-rows"), report.incomplete.map(function (row) {
      return node("tr", {}, [
        node("td", {}, [node("button", { type: "button", "class": "ghost is-small", text: row.path, click: function () { PIM.openObject(row.id); } })]),
        node("td", {}, row.languages.filter(function (rate) { return rate.missing; }).map(function (rate) {
          var names = rate.missing.map(function (name) { return titleOf(channel, name); }).join(", ");
          return node("div", { text: (rate.language ? rate.language + " " : "") + rate.percent + " %: " + names });
        }))
      ]);
    }));
    var hidden = report.total - report.complete - report.incomplete.length;
    el("more").hidden = hidden < 1;
    el("more").textContent = t("%d more objects are incomplete.", hidden);
    el("csv").disabled = el("json").disabled = !report.total;
  }

  function download(format) {
    var channel = state.shown;
    if (!channel) return;
    var only = el("only-complete").checked ? "&complete=1" : "";
    el("csv").disabled = el("json").disabled = true;
    notice("");
    PIM.file("channels/export?id=" + channel.id + "&format=" + format + only).then(function (blob) {
      var address = URL.createObjectURL(blob);
      var link = node("a", { href: address, download: channel.name.replace(/[\\/:*?"<>|]+/g, "-") + "." + format });
      document.body.appendChild(link);
      link.click();
      link.remove();
      window.setTimeout(function () { URL.revokeObjectURL(address); }, 10000);
    }).catch(function (error) { notice(error.message, "error"); }).then(function () { el("csv").disabled = el("json").disabled = false; });
  }

  el("new").addEventListener("click", function () { edit(null); });
  el("class").addEventListener("change", function () { chooseClass(Number(el("class").value)); renderFields(); });
  el("save").addEventListener("click", save);
  el("cancel").addEventListener("click", closeEdit);
  el("csv").addEventListener("click", function () { download("csv"); });
  el("json").addEventListener("click", function () { download("json"); });

  PIM.ready().then(function () { return PIM.request("classes"); }).then(function (answer) {
    state.classes = answer.classes.filter(function (item) { return item.fields.length; });
    state.languages = answer.languages;
    el("class").replaceChildren.apply(el("class"), state.classes.map(function (item) { return node("option", { value: String(item.id), text: item.name }); }));
    return load();
  }).catch(function (error) { notice(error.message, "error"); });
})();
