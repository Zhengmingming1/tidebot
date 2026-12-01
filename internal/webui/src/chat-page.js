  // ---------- 会话 page (P0) ----------
  // Existing sessions on the left, the open session's thread and message
  // box on the right, the thread scrolling between them. #/chat is a new blank session: the
  // first message creates it (origin "chat", its own empty folder) and the page moves to
  // #/chat/<id>; a blank session whose first message could not start is dropped again. A
  // session made from a run shows that run as its first turn. Every turn is read-only and
  // without web access unless the session has it (the server enforces both). Deleting asks in
  // an in-app dialog. Ideas: the approved wireframe (wire-session-confirm.png) and
  // siteboon/claudecodeui src/modules/sidebar/SidebarSessionItem.tsx
  // (title line + muted time line; a processing session is marked in its row).
  var CS_ID = /^[\w-]{1,64}$/;
  function csTitle(s) { return (s && s.title) || T("cs.untitled"); }
  function csAll(s) { return (s && s.turn_list) || []; }
  function csItemHtml(s, cur) {
    // a session answering its first turn has 0 turns done: say what it is doing instead
    var on = s.id === cur, sub = relDay(s.updated_at) + " · " + (s.status === "running" ? T("rc.answering") : plural(s.turns, "cs.turns_one", "cs.turns_many"));
    var tip = T(s.origin === "run" ? "cs.item_tip_run" : "cs.item_tip", { t: when(s.updated_at), n: num(s.turns), c: usd(s.cost_usd, 4) });
    return '<a class="cs-item' + (on ? " active" : "") + '" href="#/chat/' + enc(s.id) + '" data-cs="' + esc(s.id) + '"' + (on ? ' aria-current="page"' : "") + ' title="' + esc(tip) + '">' +
      '<strong class="ell">' + esc(csTitle(s)) + "</strong><small class=\"ell\">" + (s.status === "running" ? '<span class="rc-dot" aria-hidden="true"></span>' : s.origin === "run" ? ic("runs", "sm") : "") + esc(sub) + "</small></a>";
  }
  // The folder the session reads: the run's folder, or its own empty one.
  function csDirTag(s) {
    var p = (s && s.workspace_dir) || "", base = p.replace(/[\\/]+$/, "").split(/[\\/]/).pop() || p;
    var pr = (s && s.workspace_problem) || "";
    var tip = p ? T("cs.dir_tip", { p: p }) : T("cs.scratch_tip");
    if (pr) {
      var why = state.dict["rn.ws_" + pr + "_tip"] ? T("rn.ws_" + pr + "_tip") : T("rn.ws_not_found_tip");
      tip = T("cs.dir_bad_tip", { p: p, why: why });
    }
    return '<span class="rc-tag rc-dir' + (pr ? " bad" : "") + '" tabindex="0" data-tip="' + esc(tip) + '">' + ic("folder", "sm") + '<span class="ell">' + esc(p ? base : T("cs.scratch")) + "</span></span>";
  }

  // 能力 N: what the session is bound to (skills, capabilities), applied from the next turn.
  function csCapsTag(s) {
    if (!s) return "";
    var b = (s.bindings || []).filter(function (x) { return !x.missing; }), names = b.map(function (x) { return x.name; }).join("、");
    return '<button type="button" class="rc-tag rc-caps" id="cs-caps" data-tip="' + esc(b.length ? T("cs.caps_tip", { l: names }) : T("cs.caps_none_tip")) + '">' + ic("box", "sm") + esc(T("cs.caps", { n: num(b.length) })) + "</button>";
  }
  // onGone: the save found the session deleted elsewhere — the dialog closes and the
  // page explains (no error line asking to try again)
  function csCapsDialog(s, onSaved, onGone) {
    return Promise.all([api("/api/skills").catch(function () { return []; }), typeof capList === "function" ? capList().catch(function () { return []; }) : []]).then(function (r) {
      var skills = r[0] || [], caps = r[1] || [], on = {};
      (s.bindings || []).forEach(function (b) { on[b.kind + ":" + b.id] = 1; });
      var row = function (kind, id, name, sub) {
        return '<label class="cs-cap-row"><input type="checkbox" data-k="' + esc(kind) + '" value="' + esc(id) + '"' + (on[kind + ":" + id] ? " checked" : "") + '><span class="ell"><strong>' + esc(name) + "</strong>" + (sub ? "<small>" + esc(sub) + "</small>" : "") + "</span></label>";
      };
      var capRows = caps.map(function (c) { return row("capability", c.id, c.title || c.id, c.kind_label || ""); }).join("");
      var skRows = skills.map(function (k) { return row("skill", k.id, k.name, k.description || ""); }).join("");
      modal('<div class="card-head"><span class="ico">' + ic("box") + "</span><h2>" + esc(T("cs.caps_title")) + "</h2></div>" +
        '<p class="muted sm">' + esc(T("cs.caps_sub")) + "</p>" +
        (caps.length ? '<h3 class="cs-cap-h">' + esc(T("cs.caps_packs")) + '</h3><div class="cs-cap-list">' + capRows + "</div>" : "") +
        '<h3 class="cs-cap-h">' + esc(T("cs.caps_skills")) + "</h3>" + (skills.length ? '<div class="cs-cap-list">' + skRows + "</div>" : '<p class="muted sm">' + esc(T("cs.caps_no_skills")) + "</p>") +
        '<p class="field-err" id="cs-caps-err" role="alert"></p><div class="actions"><button type="button" class="btn ghost" data-close>' + esc(T("btn.cancel")) + '</button><button type="button" class="btn primary" id="cs-caps-ok">' + esc(T("btn.save")) + "</button></div>", function (root, close) {
        $("#cs-caps-ok", root).addEventListener("click", function (e) {
          var b = e.currentTarget, body = { skills: [], capabilities: [] };
          $$("input[data-k]", root).forEach(function (x) { if (x.checked) body[x.getAttribute("data-k") === "skill" ? "skills" : "capabilities"].push(x.value); });
          b.disabled = true;
          api("/api/chat-sessions/" + enc(s.id) + "/bindings", { method: "PUT", body: body }).then(function (x) { close(); toast(T("cs.caps_saved")); onSaved(x); }).catch(function (x) {
            if (onGone && rcGone404(x)) { close(); onGone(); return; }
            b.disabled = false; if (!x.auth) $("#cs-caps-err", root).textContent = rcErrText(x);
          });
        });
      });
    });
  }
  function csHeadHtml(s) {
    if (!s) return '<header class="cs-head sr-only"><h2>' + esc(T("cs.new")) + "</h2></header>";
    var from = s.origin === "run" && CS_ID.test(s.origin_run_id || "") ? '<a class="pill plain sm rc-of" href="#/runs/' + enc(s.origin_run_id) + '" data-tip="' + esc(T("cs.from_run_tip")) + '">' + ic("runs", "sm") + esc(T("cs.from_run")) + "</a>" : "";
    return '<header class="cs-head"><h2 class="ell" data-tip="' + esc(T("cs.created_tip", { t: when(s.created_at) })) + '">' + esc(csTitle(s)) + "</h2>" + from + '<span class="rc-sp"></span>' +
      '<button type="button" class="btn sm ghost" id="cs-tune" data-tip="' + esc(T("sd.tune_tip")) + '">' + ic("skills", "sm") + esc(T("sd.tune")) + "</button>" +
      '<button type="button" class="btn sm ghost" id="cs-save-task" data-tip="' + esc(T("cs.save_task_tip")) + '">' + ic("tasks", "sm") + esc(T("rd.save_task")) + "</button>" +
      '<button type="button" class="icon-btn sm danger-text" id="cs-del" aria-label="' + esc(T("cs.del")) + '" data-tip="' + esc(T("cs.del")) + '">' + ic("trash", "sm") + "</button></header>";
  }
  function csSideHtml(items, open) {
    return '<aside class="cs-side" aria-label="' + esc(T("cs.list")) + '">' +
      '<a class="btn sm cs-new' + (open ? "" : " active") + '" href="#/chat"' + (open ? "" : ' aria-current="page"') + '>' + ic("plus", "sm") + esc(T("cs.new")) + '</a><nav class="cs-list" id="cs-list" aria-label="' + esc(T("cs.list")) + '">' + items + "</nav></aside>";
  }
  function csPageHtml(list, s) {
    var cur = s ? s.id : "", hasHistory = list.length > 0;
    var items = list.length ? list.map(function (x) { return csItemHtml(x, cur); }).join("") : '<p class="cs-none">' + esc(T("cs.none")) + "</p>";
    var thread = s ? csAll(s).map(rcTurnHtml).join("") :
      '<div class="cs-empty">' + ic("chat") + "<strong>" + esc(T("cs.empty")) + "</strong><span>" + esc(T("cs.empty_sub")) + "</span></div>";
    // An empty history column shifts the first-use welcome and composer off center.
    // Keep the history accessible when it exists, without reserving space for an empty list.
    var side = hasHistory ? csSideHtml(items, !!s) : "";
    return '<h1 class="sr-only">' + esc(T("nav.chat")) + '</h1><div class="cs' + (!s ? " cs-blank" : "") + (!hasHistory ? " cs-no-history" : "") + '" id="cs">' + side +
      '<section class="cs-main" id="rc" aria-label="' + esc(csTitle(s)) + '">' + csHeadHtml(s) +
      '<div class="rc-thread cs-thread" id="rc-thread" aria-live="polite" tabindex="-1">' + thread + "</div>" +
      (s ? '<div class="cs-drafts" id="cs-draft" role="region" aria-label="' + esc(T("sd.label")) + '" hidden></div>' : "") +
      rcBoxHtml({ ph: s ? "cs.ph" : "cs.ph_new", label: "cs.label", read_tip: "cs.read_tip", tags: csDirTag(s) + csCapsTag(s), mode: s ? s.permission_mode : "exec", effort: s ? s.effort : "" }) + "</section></div>";
  }
  // The history column: names of the bindings are not shown there (bindings=0), and the
  // last list stays in memory with its fingerprint, so moving between sessions gets a
  // short {unchanged} reply instead of up to 200 rows again (since=<sig>).
  var csListLast = null;
  function csListPath() {
    return "/api/chat-sessions?limit=200&bindings=0" + (csListLast ? "&since=" + enc(csListLast.sig) : "");
  }
  function csListFrom(r) {
    if (r && r.unchanged && csListLast && r.sig === csListLast.sig) return csListLast.list;
    var list = (r && r.sessions) || [];
    csListLast = r && r.sig && r.sessions ? { sig: r.sig, list: list } : null;
    return list;
  }
  // The history column follows the other sessions too (one answering in another tab, a
  // turn finishing, a session made or deleted elsewhere). The event stream already says
  // when runs start or stop (busy) and when anything was written (rev): busy asks at once,
  // rev at most every CS_LIST_GAP_MS, and without the stream a CS_LIST_POLL_MS check does
  // it while the page is visible. Each ask sends since=<sig>, so a list that didn't move
  // costs a 52 B {unchanged}; a list that moved patches only the rows whose HTML changed and
  // moves the rest into order (no redraw, focus and scroll kept); a stream that (re)connects
  // checks once, since changes may have been missed while it was down. A page opened with no
  // history (no column, see csPageHtml) watches too: the first session made elsewhere adds
  // the column in place (composer, its text and focus untouched) instead of needing a reload.
  // Idea:
  // open-webui/open-webui src/lib/components/layout/Sidebar.svelte (chatActiveEventHandler
  // marks rows from socket "chat:active" / "chat:list" events, refreshChatRows on reconnect,
  // while the open chat keeps its own state); only the idea, not the code.
  var CS_LIST_GAP_MS = 3000, CS_LIST_POLL_MS = 15000;
  var csListWatch = { at: 0, t: null, busy: false, again: false, iv: null, cur: "" };
  function csListPoke(now) {
    if (!$("#cs")) return;
    if (csListWatch.busy) { csListWatch.again = true; return; }
    var wait = now ? 0 : Math.max(0, csListWatch.at + CS_LIST_GAP_MS - Date.now());
    if (csListWatch.t && !now) return; // already due
    clearTimeout(csListWatch.t);
    csListWatch.t = setTimeout(function () { csListWatch.t = null; csListRefresh(); }, wait);
  }
  function csListRefresh() {
    var page = $("#cs"), nav = $("#cs-list");
    if (!page || csListWatch.busy || document.hidden) return Promise.resolve();
    csListWatch.busy = true; csListWatch.at = Date.now();
    var keep = csListLast;
    return api(csListPath(), { fresh: true }).then(function (r) {
      if (r && r.unchanged && keep && r.sig === keep.sig) return;
      var list = csListFrom(r); // an {unchanged} we can't match drops the sig: full list next time
      if (!r || !Array.isArray(r.sessions) || !document.contains(page)) return;
      if (nav) csListPatch(nav, list);
      else csListAdd(page, list);
    }).catch(function () {}).then(function () {
      csListWatch.busy = false;
      if (csListWatch.again) { csListWatch.again = false; csListPoke(false); }
    });
  }
  // Rows deleted elsewhere go, except the open session's: it stays in place until its own
  // read says 404 (csListWatch.check, one short request: it may only have dropped out of the
  // newest 200), then csGone greys it with the reason. A list emptied elsewhere leaves only
  // that row, or 「还没有会话」 in the column (same width, nothing jumps).
  function csListPatch(nav, list) {
    var act = $(".cs-item.active", nav), cur = act ? act.getAttribute("data-cs") : "";
    var a = document.activeElement, focus = a && nav.contains(a) ? a.getAttribute("data-cs") : null;
    var kids = $$(".cs-item", nav), old = {}, keep = new Set(), out = [], curAt = -1;
    kids.forEach(function (el, i) { old[el.getAttribute("data-cs")] = el; if (el === act) curAt = i; });
    list.forEach(function (x) {
      var html = csItemHtml(x, cur), el = old[x.id];
      if (!el || (el._h !== html && el.outerHTML !== html)) {
        var tmp = document.createElement("div"); tmp.innerHTML = html; el = tmp.firstChild;
      }
      el._h = html; keep.add(el); out.push(el);
    });
    var missing = act && !keep.has(act);
    if (missing) { keep.add(act); out.splice(Math.min(curAt, out.length), 0, act); }
    var none = $(".cs-none", nav); if (none && out.length) none.remove();
    kids.forEach(function (el) { if (!keep.has(el)) el.remove(); });
    out.forEach(function (el, i) { if (nav.children[i] !== el) nav.insertBefore(el, nav.children[i] || null); });
    if (!out.length && !none) nav.insertAdjacentHTML("beforeend", '<p class="cs-none">' + esc(T("cs.none")) + "</p>");
    if (focus) { var f = $('[data-cs="' + focus + '"]', nav); if (f && f !== document.activeElement) f.focus({ preventScroll: true }); }
    if (missing && !act.classList.contains("gone") && csListWatch.check) csListWatch.check();
  }
  // The open session was deleted elsewhere (its read or a send said 404). The page stays
  // readable instead of jumping away: the row greys out with the reason, the actions that
  // would only fail are disabled, and a note offers a new session that takes whatever is
  // in the message box along (draft "cs_new"). Contrast:
  // open-webui/open-webui src/lib/components/chat/Chat.svelte (refreshChat: a chat that
  // fails to load is cleared and the page goes to "/"); only the idea, not the code.
  function csRowGone(el) {
    if (!el || el.classList.contains("gone")) return;
    el.classList.add("gone"); el.setAttribute("aria-disabled", "true"); el.title = T("cs.gone_tip");
  }
  // u: the skill drafts whose changes were not saved as a version (they lived in the
  // session folder, so the delete took them along); named on a second line
  function csGone(sec, id, u) {
    csRowGone($('#cs-list [data-cs="' + id + '"]'));
    $$(".cs-head button, #cs-caps, #cs-draft button", sec).forEach(function (b) { b.disabled = true; });
    if ($("#cs-gone", sec)) return;
    var form = $("#rc-form", sec);
    if (!form) return;
    var dr = csGoneDrafts(u);
    form.insertAdjacentHTML("beforebegin", '<div class="cs-gone" id="cs-gone" role="status">' + ic("info", "sm") + '<span class="cs-gone-txt"><span class="ell" data-tip="' + esc(T("cs.gone_tip_long")) + '">' + esc(T("cs.gone")) + "</span>" +
      (dr ? '<span class="ell" id="cs-gone-dr" data-tip="' + esc(dr + " " + T("cs.gone_drafts_tip")) + '">' + esc(dr) + "</span>" : "") + "</span>" +
      '<button type="button" class="btn sm primary" id="cs-gone-new" data-tip="' + esc(T("cs.gone_new_tip")) + '">' + ic("plus", "sm") + esc(T("cs.gone_new")) + "</button></div>");
    $("#cs-gone-new", sec).addEventListener("click", function () {
      csGoneCarry(id, ($("#rc-in", sec) || {}).value || "");
      location.hash = "#/chat";
    });
  }
  // csGoneCarry moves the typed text to the new session's draft (after any text already
  // waiting there) and drops the deleted session's draft.
  function csGoneCarry(id, text) {
    if (String(text).trim()) {
      var was = draftLoad("cs_new"), prev = was ? was.text.replace(/\s+$/, "") : "";
      draftSave("cs_new", prev && prev !== text ? prev + "\n\n" + text : text);
    }
    draftClear("cs_" + id);
  }
  function csGoneDrafts(u) {
    u = u || [];
    return u.length ? T("cs.gone_drafts", { n: u.length, l: csNameList(u) }) : "";
  }
  // up to 5 names, joined the way the UI language writes lists
  function csNameList(u) {
    return u.slice(0, 5).join(/^zh/.test(state.lang || "") ? "、" : ", ") + (u.length > 5 ? "…" : "");
  }
  // The first session(s) on a page that had none: add the column like csPageHtml would.
  function csListAdd(page, list) {
    if (!list.length || $("#cs-list")) return;
    var cur = csListWatch.cur;
    page.insertAdjacentHTML("afterbegin", csSideHtml(list.map(function (x) { return csItemHtml(x, cur); }).join(""), !!cur));
    page.classList.remove("cs-no-history");
    $$("#cs-list .cs-item").forEach(function (el, i) { if (list[i]) el._h = csItemHtml(list[i], cur); });
  }
  function csListTimer() { // started by the first 会话 page, then idles off it
    if (csListWatch.iv) return;
    csListWatch.iv = setInterval(function () { if (state.csrf && !document.hidden && !evsLive() && $("#cs")) csListRefresh(); }, CS_LIST_POLL_MS);
  }
  function renderChat(id) {
    if (id && !CS_ID.test(id)) id = "";
    return Promise.all([api(csListPath(), { fresh: true }), id ? api("/api/chat-sessions/" + enc(id) + "?caps=1&drafts=1", { fresh: true }) : null]).then(function (r) {
      var list = csListFrom(r[0]), s = r[1];
      mount(csPageHtml(list, s), "chat", s ? [[T("nav.chat"), "#/chat"], [csTitle(s)]] : [[T("nav.chat")]]);
      $$("#cs-list .cs-item").forEach(function (el, i) { if (list[i]) el._h = csItemHtml(list[i], s ? s.id : ""); });
      csListWatch.cur = s ? s.id : ""; csListWatch.check = null;
      csListTimer();
      var sec = $("#rc"), thread = $("#rc-thread", sec), stick = true;
      thread.addEventListener("scroll", function () { stick = thread.scrollTop + thread.clientHeight >= thread.scrollHeight - 32; }, { passive: true });
      var bottom = function () { if (stick) thread.scrollTop = thread.scrollHeight; };
      if (!s) {
        bindChat(sec, {
          id: "", key: "cs_new", ph: "cs.ph_new", send_tip: "cs.send_tip", dropEmpty: true, turns: csAll,
          create: function (mode, effort) { return api("/api/chat-sessions", { method: "POST", body: { origin: "chat", permission_mode: mode, effort: effort } }); },
          onSent: function (x) { location.hash = "#/chat/" + enc(x.id); return true; }
        });
        $("#rc-in", sec).focus();
        return;
      }
      var chat = bindChat(sec, {
        id: s.id, key: "cs_" + s.id, ph: "cs.ph", send_tip: "cs.send_tip", pre: s, turns: csAll,
        // the skill drafts come with the session (when no turn is being answered)
        query: function () { return "drafts=1"; },
        // the list row follows the session (busy dot, turns, title) without redrawing the list
        onPaint: function (x) {
          if (drafts) drafts.session(x);
          var dir = $(".rc-dir", sec);
          if (dir) {
            var tmp = document.createElement("div"); tmp.innerHTML = csDirTag(x);
            if (tmp.firstChild && dir.outerHTML !== tmp.firstChild.outerHTML) dir.replaceWith(tmp.firstChild);
          }
          var el = $('[data-cs="' + s.id + '"]'), html = csItemHtml(x, s.id);
          if (el && el._h !== html && el.outerHTML !== html) { var tmp = document.createElement("div"); tmp.innerHTML = html; el.replaceWith(tmp.firstChild); $('[data-cs="' + s.id + '"]')._h = html; }
          requestAnimationFrame(bottom);
        },
        // the drafts went with the session: the bar stops offering their buttons and
        // names the unsaved ones (last known state; the server has nothing left to ask)
        onGone: function () { csGone(sec, s.id, drafts ? drafts.gone() : []); }
      });
      csListWatch.check = chat.load;
      thread.scrollTop = thread.scrollHeight;
      var drafts = csDraftBar(sec, s);
      // The head buttons' answers may be the first to find the session deleted elsewhere,
      // or come back after the page learned it: either way the gone note explains it, no
      // error toast, and a button csGone turned off stays off (chat.lost / chat.isGone).
      var lostOr = function (f) { return function (x) { if (rcGone404(x)) chat.lost(); else f(x); }; };
      $("#cs-save-task", sec).addEventListener("click", function (e) {
        var b = e.currentTarget; b.disabled = true;
        api("/api/chat-sessions/" + enc(s.id) + "/task-preset", { fresh: true }).then(function (p) { if (!chat.isGone()) taskFormModal(null, p); }).catch(lostOr(fail)).then(function () { b.disabled = chat.isGone(); });
      });
      var cur = s, wireCaps = function () {
        var btn = $("#cs-caps");
        if (btn) btn.addEventListener("click", function () {
          if (chat.isGone()) return;
          csCapsDialog(cur, function (x) {
            cur.bindings = x.bindings;
            var old = $("#cs-caps"), tmp = document.createElement("div"); tmp.innerHTML = csCapsTag(cur);
            if (old) { tmp.firstChild.disabled = chat.isGone(); old.replaceWith(tmp.firstChild); wireCaps(); }
          }, chat.lost).catch(fail);
        });
      };
      wireCaps();
      // P5: one way to tune a skill here — 「改技能」 (the draft loop). The older AI
      // 「优化技能」 proposal lives on the skill page under 进阶.
      var grants=document.createElement("button");grants.type="button";grants.className="btn sm ghost";grants.textContent=T("cap.external_tools");$(".cs-head",sec).insertBefore(grants,$("#cs-del",sec));grants.addEventListener("click",function(){if(!chat.isGone())capGrantsDialog(s.id,chat.lost).catch(lostOr(fail));});
      $("#cs-del").addEventListener("click", function (e) {
        var b = e.currentTarget;
        // a draft's unsaved changes live only in the session folder: name them before
        // they go with it (the bar's state may be a turn old, so ask once)
        b.disabled = true;
        (drafts ? drafts.unsaved() : Promise.resolve([])).then(function (u) {
          b.disabled = chat.isGone();
          return !b.disabled && confirmDialog({ title: T("cs.del_title"), body: csDelBody(u), ok: T("cs.del"), danger: true });
        }).then(function (y) {
          if (!y) return;
          b.disabled = true;
          var done = function () {
            toast(T("cs.deleted"));
            draftClear("cs_" + s.id);
            if (location.hash === "#/chat/" + enc(s.id) || location.hash === "#/chat/" + s.id) location.hash = "#/chat";
          };
          // deleted elsewhere while the confirmation was open: what was asked for is done
          return api("/api/chat-sessions/" + enc(s.id), { method: "DELETE" }).then(done, function (x) { if (rcGone404(x)) done(); else throw x; });
        }).catch(function (x) { b.disabled = chat.isGone(); if (!x.auth) toast(rcErrText(x), true); });
      });
    });
  }

  // Skill draft bar (P3): tune skills without leaving the session. 改技能 copies a
  // skill into a draft of its own (a session may tune several of its skills, one row
  // each); every later turn loads the drafts (and, in a session that may change files,
  // the model edits them). 用草稿试跑 sends the first request again; 保存为版本 stores
  // a draft as a version without using it; 采用 (an in-app confirmation naming the
  // tasks it changes) makes it current. Nothing adopts by itself.
  function csDraftList(d) {
    return d ? (d.drafts || (d.active ? [d] : [])) : [];
  }
  // the session's skills that have no draft yet
  function csDraftFree(d) {
    var have = {};
    csDraftList(d).forEach(function (x) { have[x.skill_id] = true; });
    return ((d && d.skills) || []).filter(function (k) { return !have[k.id]; });
  }
  // lost: the session was deleted elsewhere (csDraftBar.gone) — the draft folder went
  // with it, so say so instead of "有改动" and grey the row (buttons are already off)
  function csDraftRowHtml(x, first, editable, off, lost) {
    var state = lost ? T(x.unsaved ? "sd.st_gone" : "sd.st_gone_kept") : x.unsaved ? T("sd.st_changed") : x.saved && x.saved.status === "pending" ? T("sd.st_saved", { v: x.saved.no }) : x.changed ? T("sd.st_saved_old") : T("sd.st_same");
    var tip = lost ? T(x.unsaved ? "sd.gone_tip" : "sd.gone_kept_tip", { s: x.skill_name }) : T("sd.tip", { s: x.skill_name, v: x.base_no, cur: x.current_no, n: x.files }) + (editable ? "" : " " + T("sd.read_tip"));
    var pend = x.saved && x.saved.status === "pending", stale = !lost && draftStale(x);
    // label + stale mark in one cell, then one cell per button: with CSS subgrid the
    // rows share their columns, so 保存 / 采用 / ✕ line up whatever 采用 vN says and
    // whether the row has 试跑 (see .cs-drafts in styles.css)
    return '<div class="cs-draft' + (first ? " has-try" : "") + (lost ? " gone" : "") + '" data-skill="' + esc(x.skill_id) + '"><span class="cs-draft-main"><span class="cs-draft-lbl" tabindex="0" data-tip="' + esc(tip) + '">' + ic("skills", "sm") + '<strong class="ell">' + esc(T("sd.title", { s: x.skill_name })) + "</strong>" +
      '<span class="cs-draft-v">v' + esc(String(x.base_no || "?")) + "</span>" + '<span class="cs-draft-st' + (lost ? " lost" : x.unsaved ? " on" : "") + '">' + esc(state) + "</span>" +
      (editable || lost ? "" : '<span class="cs-draft-ro" aria-hidden="true">' + ic("eye", "sm") + "</span>") + "</span>" +
      (stale ? '<span class="cs-draft-stale" tabindex="0" role="img" aria-label="' + esc(T("sd.stale_tip", { cur: x.current_no, v: x.base_no })) + '" data-tip="' + esc(T("sd.stale_tip", { cur: x.current_no, v: x.base_no })) + '">' + ic("info", "sm") + "</span>" : "") + "</span>" +
      // one turn loads every draft: one 试跑 for all of them, on the first row
      (first ? '<button type="button" class="btn sm" data-dr="try"' + off + ' data-tip="' + esc(T("sd.try_tip")) + '">' + ic("play", "sm") + esc(T("sd.try")) + "</button>" : "") +
      '<button type="button" class="btn sm" data-dr="save"' + (x.unsaved && !off ? "" : " disabled") + ' data-tip="' + esc(T("sd.save_tip")) + '">' + ic("check", "sm") + esc(T("sd.save")) + "</button>" +
      '<button type="button" class="btn sm primary" data-dr="adopt"' + (pend && !off ? "" : " disabled") + ' data-tip="' + esc(T(pend ? "sd.adopt_tip" : "sd.adopt_none_tip")) + '">' + esc(pend ? T("sd.adopt_v", { v: x.saved.no }) : T("sd.adopt")) + "</button>" +
      '<button type="button" class="icon-btn sm" data-dr="discard"' + off + ' aria-label="' + esc(T("sd.discard_named", { s: x.skill_name })) + '" data-tip="' + esc(T("sd.discard_tip")) + '">' + ic("x", "sm") + "</button></div>";
  }
  function csDraftBar(sec, ses) {
    var box = $("#cs-draft", sec), tune = $("#cs-tune", sec), d = null, cur = ses, wasBusy = false, busyOp = false, gone = false;
    if (!box || !tune) return null;
    var base = "/api/chat-sessions/" + enc(ses.id) + "/draft";
    var editable = function () { return (cur && cur.permission_mode) !== "read"; };
    var running = function () { return !!(cur && cur.status === "running"); };
    var paint = function () {
      var list = csDraftList(d);
      // 改技能 stays while a skill of the session has no draft yet
      tune.hidden = !!(list.length && !csDraftFree(d).length);
      if (!list.length) { box.hidden = true; box.innerHTML = ""; box._h = ""; return; }
      // gone: deleted elsewhere — a late answer of ours must not turn the buttons back on
      var off = running() || busyOp || gone ? " disabled" : "", ed = editable();
      var html = list.map(function (x, i) { return csDraftRowHtml(x, i === 0, ed, off, gone); }).join("");
      if (box._h !== html) { box.innerHTML = html; box._h = html; }
      box.hidden = false;
    };
    var load = function () { return api(base, { fresh: true }).then(function (x) { if (!gone) { d = x; paint(); } return x; }); };
    var act = function (p) {
      busyOp = true; paint();
      return p.then(function (x) { if (!gone) d = x; return x; }).catch(function (e) {
        if (!e.auth && !gone) toast(csDraftErr(e), true);
        // the skill changed since this page loaded: show the new current version, so
        // the next 采用 names what it replaces
        if (e && e.data && e.data.code === "draft_stale") load().catch(function () {});
        return null;
      }).then(function (x) { busyOp = false; paint(); return x; });
    };
    tune.addEventListener("click", function () {
      if (gone) return;
      if (running()) { toast(T("rc.err_busy"), true); return; }
      (d ? Promise.resolve(d) : load()).then(function (x) {
        if (!(x.skills || []).length) { toast(T("sd.no_skill"), true); return; }
        var sk = csDraftFree(x);
        if (!sk.length) { toast(T("sd.all_drafted")); return; }
        return (sk.length === 1 ? Promise.resolve(sk[0].id) : csPickSkill(sk)).then(function (id) {
          if (!id) return;
          return act(api(base, { method: "POST", body: { skill_id: id } })).then(function (y) { if (y) toast(T(editable() ? "sd.started" : "sd.started_ro", { s: y.skill_name })); });
        });
      }).catch(fail);
    });
    box.addEventListener("click", function (e) {
      var b = e.target.closest("[data-dr]"), row = b && b.closest("[data-skill]");
      if (!b || b.disabled || gone || !d || !row) return;
      var sid = row.getAttribute("data-skill"), x = csDraftList(d).filter(function (y) { return y.skill_id === sid; })[0];
      if (!x) return;
      var what = b.getAttribute("data-dr");
      if (what === "try") {
        var first = csFirstRequest(cur), ta = $("#rc-in", sec), form = $("#rc-form", sec);
        if (!ta || !form) return;
        ta.value = first ? T("sd.try_msg", { p: first }) : T("sd.try_msg_none");
        ta.dispatchEvent(new Event("input", { bubbles: true }));
        form.requestSubmit();
      } else if (what === "save") {
        act(api(base + "/save", { method: "POST", body: { skill_id: sid } })).then(function (y) { if (y && y.saved) toast(T("sd.saved", { v: y.saved.no })); });
      } else if (what === "adopt") {
        var a = x.affects || { follow: [], pinned: 0 }, f = a.follow || [], over = draftStale(x) ? x.current_version_id : "";
        confirmDialog({ icon: "skills", title: T("sd.adopt_title", { s: x.skill_name, v: x.saved.no }), danger: !!over,
          body: T("sd.adopt_body") + (over ? "\n" + T("sd.adopt_stale", { cur: x.current_no, v: x.base_no }) : "") + "\n" + (f.length ? T("sd.adopt_follow", { n: f.length, l: f.slice(0, 8).join("、") + (f.length > 8 ? "…" : "") }) : T("sd.adopt_follow_none")) + (a.pinned ? "\n" + T("sd.adopt_pinned", { n: a.pinned }) : ""),
          ok: T("sd.adopt_v", { v: x.saved.no }) }).then(function (y) {
          if (!y) return;
          return act(api(base + "/adopt", { method: "POST", body: over ? { skill_id: sid, expect_current: over } : { skill_id: sid } })).then(function (z) { if (z) toast(T("sd.adopted", { s: x.skill_name })); });
        });
      } else if (what === "discard") {
        (x.unsaved ? confirmDialog({ title: T("sd.discard_title"), body: T("sd.discard_body_named", { s: x.skill_name }), ok: T("sd.discard"), danger: true }) : Promise.resolve(true)).then(function (y) {
          if (y) act(api(base + "?skill_id=" + enc(sid), { method: "DELETE" }));
        });
      }
    });
    // the drafts that came with the session read (GET …?drafts=1) are used once, instead
    // of asking; none came (an older server, a failed read): ask as before. Ignored while
    // an action of ours is out (its answer is newer).
    var take = function (x) {
      var e = x && x.draft;
      if (x) delete x.draft;
      if (!e || typeof e !== "object" || busyOp) return false;
      d = e; return true;
    };
    wasBusy = running();
    if (take(ses)) paint(); else load().catch(function () {});
    return {
      // names of the skills whose draft has changes not saved as a version (fresh
      // read; the last known state when that fails)
      // the session was deleted elsewhere: freeze the bar (buttons off, later answers
      // ignored) and return the unsaved drafts that went with it
      gone: function () {
        gone = true; tune.disabled = true; paint();
        return csDraftUnsaved(d);
      },
      unsaved: function () {
        return load().catch(function () { return d; }).then(function (x) { return csDraftUnsaved(x); });
      },
      // the session repainted: a finished turn may have changed the drafts
      session: function (x) {
        if (gone) return;
        var was = wasBusy, got = take(x); cur = x || cur; wasBusy = running();
        if (was && !wasBusy && !got && csDraftList(d).length) load().catch(function () {}); else paint();
      }
    };
  }
  function csDraftUnsaved(d) {
    return csDraftList(d).filter(function (x) { return x.unsaved; }).map(function (x) { return x.skill_name || x.skill_id; });
  }
  // the 删除会话 confirmation: unsaved draft changes are lost with the session
  // (versions already saved stay with the skill)
  function csDelBody(u) {
    u = u || [];
    return T("cs.del_body") + (u.length ? "\n" + T("cs.del_drafts", { n: u.length, l: csNameList(u) }) : "");
  }
  // The skill's current version is neither the one the draft started from nor the
  // one saved from it (adopted in another session, edited or switched on the skill
  // page since): 采用 would replace that version, so the bar and the confirmation say so.
  function draftStale(d) {
    return !!(d && d.current_version_id && d.current_version_id !== d.base_version_id && !(d.saved && d.saved.version_id === d.current_version_id));
  }
  function csDraftErr(e) {
    var code = e && e.data && e.data.code;
    if (code === "draft_stale") return T("rc.err_draft_stale");
    if (code === "draft_checks") return T("rc.err_draft_checks") + " (" + String((e.message || "").split(": ").pop()) + ")";
    return rcErrText(e) || T("err.generic");
  }
  // the request a 试跑 repeats: the run the session continues, else its first message
  function csFirstRequest(s) {
    var t = csAll(s).filter(function (x) { return x.message; })[0];
    return t ? String(t.message).slice(0, 4000) : "";
  }
  function csPickSkill(skills) {
    return new Promise(function (resolve) {
      var done = false;
      modal('<div class="card-head"><span class="ico">' + ic("skills") + "</span><h2>" + esc(T("sd.pick_title")) + '</h2></div><p class="muted sm">' + esc(T("sd.pick_sub")) + '</p><div class="cs-cap-list">' +
        skills.map(function (k, i) { return '<label class="cs-cap-row"><input type="radio" name="dr-pick" value="' + esc(k.id) + '"' + (i ? "" : " checked") + '><span class="ell"><strong>' + esc(k.name || k.id) + "</strong></span></label>"; }).join("") +
        '</div><div class="actions"><button type="button" class="btn ghost" data-close>' + esc(T("btn.cancel")) + '</button><button type="button" class="btn primary" id="dr-pick-ok">' + esc(T("sd.tune")) + "</button></div>", function (root, close) {
        var ok = $("#dr-pick-ok", root);
        ok.addEventListener("click", function () { var c = $('input[name="dr-pick"]:checked', root); done = true; close(); resolve(c ? c.value : ""); });
        var obs = new MutationObserver(function () { if (!root.contains(ok)) { obs.disconnect(); if (!done) resolve(""); } });
        obs.observe(root, { childList: true });
      });
    });
  }
