  // ---------- run page: continue the conversation (会话 P0) ----------
  // A finished run gets a message box under it. The first message makes the run a session
  // (POST /api/chat-sessions, the same run always gives the same session), every message is
  // one turn (POST …/turns) that runs `claude -p --resume` read-only. The turns show under
  // the run in order: question, answer, cost; the one being answered shows a status line
  // with elapsed time and Stop and the run's live log lines. Ideas: siteboon/claudecodeui
  // src/modules/chat/composer/ActivityIndicator.tsx (inline "working · 12s · stop" line
  // above the composer while a turn runs) and QueuedMessageCard.tsx (composer state says
  // why it can't send); tidebot keeps one turn at a time (409 busy) instead of a queue.
  var RC_LIVE_MAX = 200, RC_POLL_MS = 1500, rcEs = null, rcEsRun = "", rcTick = null;
  function stopChatStream() { if (rcEs) { rcEs.close(); rcEs = null; rcEsRun = ""; } }
  // rcGone404: the answer says the session itself is gone (deleted elsewhere), not that a
  // route is unavailable (those 404s carry no code)
  function rcGone404(e) { return !!(e && e.status === 404 && e.data && e.data.code === "not_found"); }
  function rcDone(st) { return st === "succeeded" || st === "failed" || st === "timeout" || st === "canceled"; }
  function rcBusy(st) { return st === "running" || st === "queued"; }
  function rcDraftKey(id) { return "rc_" + id; }
  // Stable codes from /api/chat-sessions → the viewer's language; anything else as sent.
  function rcErrText(e) {
    var code = e && e.data && e.data.code;
    if (code === "dir") {
      var tip = "rn.ws_" + String(e.data.problem || "") + "_tip";
      return T("rc.err_dir", { why: state.dict[tip] ? T(tip) : T("rn.ws_not_found_tip") });
    }
    return code && state.dict["rc.err_" + code] ? T("rc.err_" + code) : (e && e.message) || "";
  }
  // The title row of a turn's own run page: which session it is part of, linking back.
  function runChatOfHtml(r) {
    var cs = r.chat_session;
    if (!cs || !(cs.turn > 0) || !/^[\w-]{1,64}$/.test(cs.origin_run_id || "")) return "";
    return '<a class="pill plain sm rc-of" href="#/runs/' + enc(cs.origin_run_id) + '" data-tip="' + esc(T("rc.of_tip")) + '">' + ic("chat", "sm") + esc(T("rc.of", { n: num(cs.turn) })) + "</a>";
  }
  // The run a session continues: its turns come with the page (one paint, no skeleton).
  function runChatPreload(r) {
    var cs = r.chat_session;
    if (!cs || cs.turn !== 0 || !rcDone(r.status)) return r;
    // came with the run (GET /api/runs/{id}?chat=1); older servers or a failed read: ask
    if (r.chat && r.chat.id === cs.id) { r._chat = r.chat; delete r.chat; return r; }
    return api("/api/chat-sessions/" + enc(cs.id) + "?caps=1", { fresh: true }).then(function (s) { r._chat = s; return r; }, function () { return r; });
  }
  function rcTurns(s) { return ((s && s.turn_list) || []).filter(function (t) { return t.index > 0; }); }
  // The section under a finished run (not under a session's later turns: their thread is on
  // the run they continue).
  function runChatHtml(r) {
    var cs = r.chat_session;
    if ((cs && cs.turn > 0) || r.trigger === "session" || !rcDone(r.status)) return "";
    var pre = rcTurns(r._chat);
    return '<section class="rc" id="rc" aria-label="' + esc(T("rc.title")) + '"><div class="rc-sep" id="rc-sep"' + (pre.length || (cs && !r._chat) ? "" : " hidden") + "><span>" + esc(T("rc.title")) + '</span>' + rcOpenHtml(cs && cs.id) + '</div><div class="rc-thread" id="rc-thread" aria-live="polite">' +
      (r._chat ? pre.map(rcTurnHtml).join("") : cs ? skeleton("list") : "") + "</div>" +
      rcBoxHtml({ mode: (r._chat && r._chat.permission_mode) || r.run_mode || "read", effort: r._chat ? r._chat.effort : r.effort }) + "</section>";
  }
  // The message box (run page and session page). o.ph / o.label / o.read_tip: other words;
  // o.tags: extra tags before 只读 (the session page's folder).
  function rcBoxHtml(o) {
    return '<form class="rc-box" id="rc-form" novalidate><label class="sr-only" for="rc-in">' + esc(T(o.label || "rc.label")) + "</label>" +
      '<textarea id="rc-in" rows="1" maxlength="16384" data-noguard placeholder="' + esc(T(o.ph || "rc.ph")) + '"></textarea>' +
      '<div class="rc-bar"><span class="rc-tags">' + (o.tags || "") + rcModeHtml(o.mode || "read", o.read_tip) + rcEffortHtml(o.effort) +
      '<span class="rc-tag rc-noweb" id="rc-noweb" tabindex="0" data-tip="' + esc(T("rc.noweb_tip")) + '">' + ic("offline", "sm") + esc(T("rc.noweb")) + "</span></span>" +
      '<span class="rc-meta" id="rc-meta"></span>' +
      '<button type="submit" class="btn primary sm" id="rc-send">' + ic("send", "sm") + esc(T("rc.send")) + "</button></div>" +
      '<p class="field-err" id="rc-err" role="alert"></p></form>';
  }
  // rcModeHtml: the session's permission level (只读 / 可修改 / 可执行命令) as a small
  // select in the message box; the tooltip says what the chosen level allows.
  function rcModeHtml(mode, readTip) {
    var m = mode === "edit" || mode === "exec" ? mode : "read";
    var tipOf = function (v) { return T(v === "read" ? readTip || "rc.read_tip" : "rn." + v + "_tip"); };
    return '<label class="rc-tag rc-mode" data-tip="' + esc(tipOf(m)) + '" data-read-tip="' + esc(readTip || "rc.read_tip") + '">' + ic({ read: "eye", edit: "edit", exec: "terminal" }[m], "sm") +
      '<select id="rc-mode" aria-label="' + esc(T("rn.mode")) + '">' + ["read", "edit", "exec"].map(function (v) { return '<option value="' + v + '"' + (v === m ? " selected" : "") + ">" + esc(T("rn." + v)) + "</option>"; }).join("") + "</select></label>";
  }
  // rcEffortHtml: the --effort the session's next turns use, as a small select
  // beside the permission level ("" = not passed, Claude Code decides).
  function rcEffortHtml(effort) {
    var e = effort === "low" || effort === "medium" || effort === "high" ? effort : "";
    return '<label class="rc-tag rc-effort" data-tip="' + esc(T("rc.effort_tip")) + '">' + ic("sparkle", "sm") +
      '<select id="rc-effort" aria-label="' + esc(T("tf.effort")) + '">' + ["", "low", "medium", "high"].map(function (v) { return '<option value="' + v + '"' + (v === e ? " selected" : "") + ">" + esc(T("rc.effort_" + (v || "auto"))) + "</option>"; }).join("") + "</select></label>";
  }
  // rcFitSelect: a native select is as wide as its longest option; the message
  // box's small selects follow the chosen one instead (canvas measure, works the
  // same in every webview; no-op where there is no layout).
  var rcFitCtx = null;
  function rcFitSelect(sel) {
    if (!sel || typeof getComputedStyle !== "function") return;
    var o = sel.options[sel.selectedIndex];
    if (!o) return;
    if (!rcFitCtx) { var cv = document.createElement("canvas"); rcFitCtx = cv.getContext && cv.getContext("2d"); }
    if (!rcFitCtx) return;
    var cs = getComputedStyle(sel);
    rcFitCtx.font = cs.fontWeight + " " + cs.fontSize + " " + cs.fontFamily;
    var w = Math.ceil(rcFitCtx.measureText(o.text).width + (parseFloat(cs.paddingLeft) || 0) + (parseFloat(cs.paddingRight) || 0)) + 2;
    if (w > 2) sel.style.width = w + "px";
  }
  // sandboxInfo: this machine's command sandbox status (from /api/settings), fetched once.
  function sandboxInfo() {
    if (state.sandbox) return Promise.resolve(state.sandbox);
    return api("/api/settings").then(function (st) { state.sandbox = st.sandbox || {}; return state.sandbox; }, function () { return {}; });
  }
  // "Open in 会话" beside the run page's divider: the same thread on the session page.
  function rcOpenHtml(id) {
    var okId = /^[\w-]{1,64}$/.test(id || "");
    return '<a class="rc-open" id="rc-open" href="' + (okId ? "#/chat/" + enc(id) : "#/chat") + '"' + (okId ? "" : " hidden") + ">" + ic("chat", "sm") + esc(T("rc.open_session")) + "</a>";
  }

  // Session-turn undo check: same GET /api/runs/{id}/undo-check as the run
  // page, but only when the user gets to a button (hover, focus, or click),
  // never from the 1.5 s poll. A short cache keeps a cancelled confirm's
  // "already edited" mark if the card is redrawn; a click always asks again.
  // Idea: cline/cline UserMessage.tsx + checkpointExistsForMessage.ts — look
  // up Restore when the user reaches it, not from when the turn ended.
  var RC_UNDO_CK_TTL = 30000, rcUndoCk = {}, rcUndoCkWait = {}, rcUndoBusy = {};
  function rcForgetUndoCheck(id) { delete rcUndoCk[id]; delete rcUndoCkWait[id]; }
  function rcUndoCkFresh(row) { return row && Date.now() - row.at < RC_UNDO_CK_TTL && row.at > 0; }
  function rcLoadUndoCheck(id, btn, fresh) {
    rcWatchUndoCkFocus();
    if (rcUndoCkWait[id]) return rcUndoCkWait[id];
    if (!fresh && rcUndoCkFresh(rcUndoCk[id])) return Promise.resolve(rcUndoCk[id].x);
    if (btn) btn.setAttribute("aria-busy", "true");
    var p = api("/api/runs/" + enc(id) + "/undo-check", { fresh: true }).then(function (x) {
      rcUndoCk[id] = { at: Date.now(), x: x || {} };
      return rcUndoCk[id].x;
    });
    rcUndoCkWait[id] = p;
    var clear = function () {
      if (rcUndoCkWait[id] === p) delete rcUndoCkWait[id];
      if (btn && document.contains(btn)) btn.removeAttribute("aria-busy");
    };
    return p.then(function (x) { clear(); return x; }, function (e) { clear(); throw e; });
  }
  // Grey the turn's undo button and, on a conflict, put the same "已改动"
  // mark used on the run page next to it (no per-file list on the card).
  function applyTurnUndoCheck(btn, x) {
    if (!btn || btn.disabled) return;
    var code = UNDO_CK_CODES[x && x.code] ? x.code : "";
    var redo = btn.getAttribute("data-rc-undo") === "redo";
    undoCkSet(btn, !!code || (x && x.whole === "conflict"), code || (x && x.whole === "conflict") ? undoCheckWarn(x, redo) : "");
    var head = btn.parentNode, mark = head && $(".rd-chg-stale", head);
    var stale = !code && x && x.whole === "conflict";
    if (stale && head && !mark) {
      mark = document.createElement("span");
      mark.className = "pill warn sm rd-chg-stale";
      mark.textContent = T("rd.chg_stale");
      head.insertBefore(mark, btn);
    }
    if (mark && !stale) mark.remove();
    if (mark && stale) {
      var wf = (x.whole_files || []).slice(0, 3);
      mark.setAttribute("data-tip", T("rd.chg_stale_tip") + (wf.length ? "\n" + wf.join(", ") : ""));
    }
  }
  function rcRestoreUndoCheck(art, t) {
    var btn = art && $("[data-rc-undo]", art), row = t && t.run_id && rcUndoCk[t.run_id];
    if (btn && row && row.x) applyTurnUndoCheck(btn, row.x);
  }
  var rcUndoCkFocus = false;
  function rcWatchUndoCkFocus() {
    if (rcUndoCkFocus || typeof window === "undefined" || !window.addEventListener) return;
    rcUndoCkFocus = true;
    window.addEventListener("focus", function () {
      Object.keys(rcUndoCk).forEach(function (id) { if (rcUndoCk[id]) rcUndoCk[id].at = 0; });
    });
  }
  // Undo / put back this turn's hunks through the same API and confirm as the
  // run page; on success the thread reloads (the poll also sees the new sig).
  // Before the confirm, a fresh check names files edited since and, when the
  // whole action would be refused, the in-app dialog shows why with OK off.
  function rcUndoTurn(t, dir, redo, btn, onDone) {
    var c = t.changes || {};
    var r = {
      id: t.run_id,
      workspace: dir || "",
      file_changes: { count: c.files || 0, patch_cut: !!c.patch_cut },
      changes_undone_at: c.undone ? "1" : "",
      changes_undone_files: !c.undone && c.undone_n > 0 ? new Array(c.undone_n) : [],
      onChanged: function () { rcForgetUndoCheck(t.run_id); if (typeof onDone === "function") onDone(); }
    };
    if (rcUndoBusy[t.run_id]) return rcUndoBusy[t.run_id];
    var p = rcLoadUndoCheck(t.run_id, btn, true).then(function (x) {
      if (btn && document.contains(btn)) applyTurnUndoCheck(btn, x || {});
      if (redo && undoCheckBlocks(x || {})) { toast(undoCheckWarn(x || {}, true), true); return; }
      return runUndoChanges(r, redo, btn, x || {});
    }, function (e) {
      if (e && e.auth) return;
      return runUndoChanges(r, redo, btn);
    });
    rcUndoBusy[t.run_id] = p;
    return p.then(function (v) { delete rcUndoBusy[t.run_id]; return v; }, function (e) { delete rcUndoBusy[t.run_id]; throw e; });
  }
  // A finished turn's recorded file changes: the same compact badge as a run
  // list row (opens that turn's run page at the file list) and an undo / put
  // back button, so the session timeline does not need a detour just to take
  // this turn's hunks back. The confirm is the run page's in-app dialog.
  function rcTurnChgHtml(t) {
    var c = t.changes;
    if (!c || !(c.files > 0)) return "";
    var tip = T("runs.chg_tip", { f: plural(c.files, "runs.chg_files_one", "runs.chg_files_many"), a: num(c.add || 0), d: num(c.del || 0) });
    if (c.undone) tip = T("runs.chg_undone_tip") + " · " + tip;
    else if (c.undone_n > 0) tip = T("runs.chg_partly_tip", { n: num(c.undone_n) }) + " · " + tip;
    var ok = /^[\w-]{1,64}$/.test(t.run_id || "");
    var cls = "chg-badge" + (c.undone ? " undone" : c.undone_n > 0 ? " partly" : "");
    var inner = ic("git", "sm") + '<span class="n">' + esc(num(c.files)) + "</span>" + (c.add ? '<span class="add">+' + esc(num(c.add)) + "</span>" : "") + (c.del ? '<span class="del">−' + esc(num(c.del)) + "</span>" : "");
    var badge = ok
      ? '<a class="' + cls + '" href="#/runs/' + enc(t.run_id) + '" data-chg-jump data-tip="' + esc(tip) + '" aria-label="' + esc(tip) + '">' + inner + "</a>"
      : '<span class="' + cls + '" data-tip="' + esc(tip) + '">' + inner + "</span>";
    if (!ok) return badge;
    var off = c.patch_cut ? T("rd.undo_off_cut") : "";
    var k = c.undone ? "rd.chg_redo" : c.undone_n > 0 ? "rd.chg_undo_rest" : "rd.chg_undo";
    return badge + '<button type="button" class="icon-btn sm" data-rc-undo="' + (c.undone ? "redo" : "undo") + '"' + (off ? " disabled" : "") +
      ' aria-label="' + esc(T(k)) + '" data-tip="' + esc(off || T(k + "_tip")) + '">' + ic(c.undone ? "redo" : "undo", "sm") + "</button>";
  }
  // The effort this turn's run actually used. The session's select can change
  // between turns, so each turn says its own in the cost (or "answering") tip.
  function rcTurnEffortTip(t) {
    var e = t.effort === "low" || t.effort === "medium" || t.effort === "high" ? t.effort : "auto";
    return T("rc.turn_effort", { e: T("tf.effort_" + e) });
  }
  // The provider and model this turn's run started with: a turn's provider can
  // differ from the session's current one (switched between turns, or the
  // provider's default model was changed later). No model = provider default.
  function rcTurnModelTip(t) {
    return T("rc.turn_model", { m: t.model || T("rc.model_default"), p: t.provider || "—" });
  }
  function rcTurnTip(t) {
    return rcTurnEffortTip(t) + "\n" + rcTurnModelTip(t);
  }
  function rcTurnHtml(t) {
    var busy = rcBusy(t.status), ok = /^[\w-]{1,64}$/.test(t.run_id || "");
    var head = '<div class="rc-a-head"><span class="rc-av">' + ic("sparkle", "sm") + "</span>";
    if (busy) head += '<span class="rc-act"' + (t.run_id ? ' data-tip="' + esc(rcTurnTip(t)) + '"' : "") + '><span class="rc-dot"></span>' + esc(T(t.status === "queued" ? "rc.queued" : "rc.answering")) + ' <span class="rc-el num" data-since="' + esc(t.created_at || "") + '"></span></span>';
    else if (t.status !== "succeeded") head += t.status ? statusPill(t.status, 0, t.error) : '<span class="muted">' + esc(T("rc.run_gone")) + "</span>";
    if (t.answer_truncated) head += '<span class="pill warn sm" data-tip="' + esc(T("rd.ans_cut_tip")) + '">' + esc(T("rd.ans_cut")) + "</span>";
    if (!busy) head += rcTurnChgHtml(t);
    head += '<span class="rc-sp"></span>';
    if (!busy && t.status) head += '<span class="rc-cost num" data-tip="' + esc(T("rc.cost_tip", { t: when(t.created_at) }) + (t.run_id ? "\n" + rcTurnTip(t) : "")) + '">' + esc(usd(t.cost_usd, 4)) + "</span>";
    if (busy && ok) head += '<button type="button" class="icon-btn sm" data-rc-stop="' + esc(t.run_id) + '" data-st="' + esc(t.status) + '" aria-label="' + esc(T("run.stop")) + '" data-tip="' + esc(T("run.stop_tip")) + '">' + ic("stop", "sm") + "</button>";
    if (!busy && t.answer) head += '<button type="button" class="icon-btn sm" data-rc-copy="' + t.index + '" aria-label="' + esc(T("rd.ans_copy")) + '" data-tip="' + esc(T("rd.ans_copy")) + '">' + ic("copy", "sm") + "</button>";
    if (ok) head += '<a class="icon-btn sm" href="#/runs/' + enc(t.run_id) + '" aria-label="' + esc(T("rc.open_run")) + '" data-tip="' + esc(T("rc.open_run")) + '">' + ic("terminal", "sm") + "</a>";
    head += "</div>";
    var body = busy ? '<div class="log rc-live" data-rc-live="' + esc(t.run_id || "") + '" tabindex="0" aria-label="' + esc(T("rd.log")) + '"></div>' :
      (t.answer ? '<div class="rc-a-body md" tabindex="0">' + mdHtml(t.answer, null) + "</div>" : "") +
      (t.error && t.status !== "succeeded" ? '<p class="rc-a-err">' + esc(runErrText(t.error_info, t.error)) + "</p>" : "") +
      (!t.answer && !t.error && t.status ? '<p class="rc-a-err muted">' + esc(T("rw.answer_missing")) + "</p>" : "");
    return '<article class="rc-turn" data-turn="' + t.index + '"><div class="rc-q"><div class="rc-bubble" data-tip="' + esc(when(t.created_at)) + '">' + esc(t.message) + "</div></div>" +
      '<div class="rc-a' + (busy ? " busy" : "") + '">' + head + body + "</div></article>";
  }
  // Live lines of the turn being answered: the run's own event stream (same lines and
  // colours as the run log), only the newest few on screen, the full log on the turn's page.
  function rcLiveLine(text) {
    var l = classifyLog(text), body = l.text, tool = "";
    if (l.kind === "tool") {
      var m = /^assistant: tool (\S+)\s?(.*)$/.exec(body) || [null, "", body]; tool = m[1]; body = m[2];
      // the input's main field, like the run log's one-line preview
      try { var o = JSON.parse(body); if (o && typeof o === "object") body = String(o.command || o.file_path || o.path || o.pattern || o.url || o.query || o.description || body); } catch (e) {}
    }
    else if (l.kind === "text") body = body.replace(/^assistant: /, "");
    else if (l.kind === "result") body = "↳ " + body.replace(/^user: /, "");
    return '<div class="ln k-' + l.kind + '"><span class="ts">' + esc(l.ts || "") + '</span><span class="tx">' + (tool ? '<span class="tool-chip">' + esc(tool) + "</span> " : "") + esc(body) + "</span></div>";
  }
  function rcStream(box, runId, onEnd) {
    if (rcEsRun === runId && rcEs) return;
    stopChatStream();
    var es = new EventSource("/api/runs/" + enc(runId) + "/events");
    rcEs = es; rcEsRun = runId;
    es.onmessage = function (ev) {
      var cur = $('[data-rc-live="' + runId + '"]');
      if (!cur) { stopChatStream(); return; }
      var stick = cur.scrollTop + cur.clientHeight >= cur.scrollHeight - 24;
      cur.insertAdjacentHTML("beforeend", rcLiveLine(ev.data));
      while (cur.childElementCount > RC_LIVE_MAX) cur.removeChild(cur.firstChild);
      if (stick) cur.scrollTop = cur.scrollHeight;
    };
    var end = function () { if (rcEs === es) stopChatStream(); else es.close(); if (onEnd) onEnd(); };
    es.addEventListener("end", end);
    es.addEventListener("idle", function () { if (rcEs === es) stopChatStream(); else es.close(); });
    es.onerror = function () { if (es.readyState === 2 && rcEs === es) stopChatStream(); };
  }
  function rcElapsed() {
    var els = $$(".rc-el[data-since]");
    if (!els.length) { clearInterval(rcTick); rcTick = null; return; }
    els.forEach(function (el) {
      var t = Date.parse(el.getAttribute("data-since")), s = isNaN(t) ? 0 : Math.max(0, Date.now() - t);
      var v = s >= 1000 ? dur(s) : "";
      if (el.textContent !== v) el.textContent = v;
    });
  }
  function bindRunChat(r) {
    var sec = $("#rc");
    if (!sec) return;
    if (r.status === "failed" || r.status === "timeout") {
      var fix = document.createElement("button"); fix.type = "button"; fix.className = "btn sm ghost"; fix.textContent = T("cap.fix_session"); sec.insertBefore(fix, sec.firstChild);
      fix.addEventListener("click", function () { fix.disabled = true; api("/api/capabilities/recover", {method:"POST",body:{run_id:r.id}}).then(function (v) { draftSave("cs_"+v.session.id,v.draft_prompt); draftFlush(); location.hash="#/chat/"+enc(v.session.id); }).catch(function(e){fix.disabled=false;fail(e);}); });
    }
    bindChat(sec, {
      id: r.chat_session ? r.chat_session.id : "", key: rcDraftKey(r.id), pre: r._chat, turns: rcTurns,
      create: function (mode, effort) { return api("/api/chat-sessions", { method: "POST", body: { run_id: r.id, permission_mode: mode, effort: effort } }); },
      onPaint: function (s) {
        var a = $("#rc-open", sec), n = $("#rc-reset", sec);
        if (n) n.remove();
        if (a && s && /^[\w-]{1,64}$/.test(s.id || "")) { a.href = "#/chat/" + enc(s.id); a.hidden = false; }
      },
      onReset: function () { rcResetNote(sec); }
    });
  }
  // The run's conversation was deleted elsewhere (its read or a send said 404): the thread
  // starts over from the run, so say so (the text typed stays) and hide 「在会话中打开」,
  // which would only land on an error page. The next send starts a new conversation.
  function rcResetNote(sec) {
    var a = $("#rc-open", sec), form = $("#rc-form", sec);
    if (a) { a.hidden = true; a.href = "#/chat"; }
    if (!form || $("#rc-reset", sec)) return;
    form.insertAdjacentHTML("beforebegin", '<div class="cs-gone" id="rc-reset" role="status">' + ic("info", "sm") + '<span class="ell" data-tip="' + esc(T("rc.reset_tip")) + '">' + esc(T("rc.reset")) + "</span></div>");
  }
  // The last turn failed because the conversation outgrew the model context, or the
  // provider's content safety check (which looks at the whole conversation) refused
  // it: every later turn would resume it and fail again, so offer to set it aside (the
  // drafts, bindings, turns and cost stay). After that, say the next message starts afresh.
  var rcCtxCodes = { run_prompt_too_long: "rc.ctx_full", run_content_filter: "rc.ctx_filter" };
  function rcCtxHtml(s) {
    if (!s || s.status === "running") return "";
    var ts = s.turn_list || [], t = ts[ts.length - 1], code = t && t.error_info && t.error_info.code;
    if (!t || !(t.index > 0) || t.status !== "failed" || !rcCtxCodes.hasOwnProperty(code)) return "";
    var k = s.context_reset ? "rc.ctx_reset" : rcCtxCodes[code];
    return '<div class="cs-gone" id="rc-ctx" role="status">' + ic("info", "sm") + '<span class="ell" data-tip="' + esc(T(k + "_tip")) + '">' + esc(T(k)) + "</span>" +
      (s.context_reset ? "" : '<button type="button" class="btn sm ghost" data-rc-fresh data-tip="' + esc(T("rc.ctx_fresh_tip")) + '">' + esc(T("rc.ctx_fresh")) + "</button>") + "</div>";
  }
  // bindChat wires a thread + message box (#rc-thread, #rc-form… inside sec) to one session.
  // o.id: the session (or "" until o.create() makes one on the first send); o.key: draft key;
  // o.pre: the session already fetched; o.turns(s): the turns to show; o.onPaint(s), o.onGone(),
  // o.onReset(), o.onSent(s): page hooks; o.query(): more of the session read's query ("drafts=1").
  function bindChat(sec, o) {
    var thread = $("#rc-thread", sec), form = $("#rc-form", sec), ta = $("#rc-in", sec), send = $("#rc-send", sec), meta = $("#rc-meta", sec), err = $("#rc-err", sec);
    var st = { id: o.id || "", ses: null, sending: false, painted: {} }, turnsOf = o.turns || rcTurns;
    var modeSel = $("#rc-mode", sec), modeLbl = modeSel && modeSel.parentNode, effSel = $("#rc-effort", sec), effBusy = false;
    var paintEffort = function (e) {
      if (!effSel) return;
      effSel.value = e === "low" || e === "medium" || e === "high" ? e : "";
      effSel.parentNode.classList.toggle("on", !!effSel.value);
      rcFitSelect(effSel);
    };
    var paintMode = function (m) {
      if (!modeSel) return;
      if (m) modeSel.value = m;
      var v = modeSel.value, tipKey = v === "read" ? modeLbl.getAttribute("data-read-tip") : "rn." + v + "_tip";
      modeLbl.setAttribute("data-tip", T(tipKey));
      var icon = $(".i", modeLbl), tmp = document.createElement("span"); tmp.innerHTML = ic({ read: "eye", edit: "edit", exec: "terminal" }[v], "sm");
      if (icon && tmp.firstChild) modeLbl.replaceChild(tmp.firstChild, icon);
      modeLbl.classList.toggle("warn", v !== "read");
      rcFitSelect(modeSel);
    };
    var key = o.key, d = draftLoad(key);
    if (d) ta.value = d.text;
    var fit = function () { ta.style.height = ""; ta.style.height = Math.min(Math.round(window.innerHeight * 0.4), ta.scrollHeight) + "px"; };
    fit();
    // a long session only gets a soft hint (more context per turn); sending never stops
    var long = function () { var s = st.ses; return !!(s && s.turn_hint && s.turns >= s.turn_hint); };
    var busy = function () { return st.sending || !!(st.ses && (st.ses.status === "running" || (st.ses.turn_list || []).some(function (t) { return t.index > 0 && rcBusy(t.status); }))); };
    var sync = function () {
      var b = busy(), empty = !ta.value.trim();
      send.disabled = b || empty || !!st.gone;
      ta.placeholder = T(o.ph || "rc.ph");
      send.setAttribute("data-tip", T(b ? "rc.busy_tip" : o.send_tip || "rc.send_tip"));
      var s = st.ses, html = "";
      if (s) html = (long() ? '<span class="pill sm" tabindex="0" data-tip="' + esc(T("rc.long_tip")) + '">' + esc(T("rc.long")) + "</span>" : "") +
        '<span class="num" tabindex="0" data-tip="' + esc(T("rc.meta_tip", { n: num(s.turns), c: usd(s.cost_usd, 4) })) + '">' + esc(T("rc.meta", { n: num(s.turns) })) + "</span>";
      if (meta._h !== html) { meta.innerHTML = html; meta._h = html; }
      var ctx = st.gone ? "" : rcCtxHtml(s), cur = $("#rc-ctx", sec);
      if (form._ctx !== ctx || !!cur !== !!ctx) {
        if (cur) cur.remove();
        if (ctx) form.insertAdjacentHTML("beforebegin", ctx);
        form._ctx = ctx;
      }
      $("#rc-noweb", sec).hidden = !!(s && s.web_access) || !!(modeSel && modeSel.value === "exec"); // command sessions have network
      if (modeSel) modeSel.disabled = b || !!st.gone;
      if (effSel) effSel.disabled = b || !!st.gone;
    };
    // keyed by turn: only a turn whose content changed is redrawn (no flicker, the live
    // lines of the turn being answered are kept)
    var paint = function (s) {
      st.ses = s;
      if (s && s.permission_mode && document.activeElement !== modeSel) paintMode(s.permission_mode);
      if (s && typeof s.effort === "string" && document.activeElement !== effSel && !effBusy) paintEffort(s.effort);
      var turns = turnsOf(s), seen = {};
      if (thread.firstElementChild && !thread.firstElementChild.classList.contains("rc-turn")) thread.innerHTML = "";
      turns.forEach(function (t) {
        var html = rcTurnHtml(t), el = $('.rc-turn[data-turn="' + t.index + '"]', thread);
        seen[t.index] = 1;
        if (el && st.painted[t.index] === html) return;
        var tmp = document.createElement("div"); tmp.innerHTML = html;
        var next = tmp.firstChild;
        if (el) thread.replaceChild(next, el); else thread.appendChild(next);
        st.painted[t.index] = html;
        rcRestoreUndoCheck(next, t);
      });
      $$(".rc-turn", thread).forEach(function (el) { if (!seen[el.getAttribute("data-turn")]) { delete st.painted[el.getAttribute("data-turn")]; el.remove(); } });
      var live = turns.filter(function (t) { return rcBusy(t.status) && t.run_id; })[0];
      if (live && live.status === "running" && /^[\w-]{1,64}$/.test(live.run_id)) rcStream(thread, live.run_id, function () { load(); });
      else if (!live) stopChatStream();
      if ($(".rc-el[data-since]", thread) && !rcTick) { rcTick = setInterval(rcElapsed, 1000); }
      var sep = $("#rc-sep", sec);
      if (sep) sep.hidden = !turns.length;
      if (o.onPaint) o.onPaint(s);
      // proposals that came with this read are used once (st.ses is painted again later)
      var cp = s.cap_proposals; delete s.cap_proposals;
      if (typeof capRefreshSession === "function") capRefreshSession(sec, s.id, false, cp);
      rcElapsed();
      sync();
      if (busy()) livePoll(load, RC_POLL_MS); else if (st.polling) stopPoll();
      st.polling = busy();
    };
    // While a turn is answered this runs every 1.5 s. The answer's live lines come over the
    // run's event stream, so most polls find nothing new: with ?since=<sig> the server says
    // {unchanged} instead of sending every turn's answer again, and nothing is re-rendered
    // (each repaint used to turn every answer's markdown into HTML again to compare it).
    var load = function () {
      if (!st.id || st.gone) return Promise.resolve();
      var id = st.id, since = st.ses && st.sig && st.sigId === id ? "since=" + enc(st.sig) : "";
      // the session's extension proposals ride along (one request per poll, not two)
      var caps = typeof capSessionQuery === "function" ? capSessionQuery(sec) : "";
      // and whatever else the page wants with the session (o.query: the chat page's drafts)
      var q = [since, caps, o.query ? o.query() : ""].filter(Boolean).join("&");
      return api("/api/chat-sessions/" + enc(id) + (q ? "?" + q : ""), { fresh: true }).then(function (s) {
        if (!document.contains(sec) || id !== st.id) return;
        if (s && s.unchanged) {
          if (s.sig === st.sig) { if (typeof capRefreshSession === "function") capRefreshSession(sec, id, false, s.cap_proposals); return; }
          st.sig = ""; return load();
        }
        st.sig = (s && s.sig) || ""; st.sigId = id;
        paint(s);
      }).catch(function (e) {
        if (!document.contains(sec)) return;
        if (e.status === 404) {
          st.sig = "";
          if (o.onGone) { gone(); return; }
          reset(); return;
        }
        if (!st.ses) thread.innerHTML = errorState(rcErrText(e));
      });
    };
    var showErr = function (m) { err.textContent = m || ""; };
    // without o.onGone (a run's chat) a deleted conversation starts over: the next send
    // creates a new one (o.create); o.onReset() lets the page explain it
    var reset = function () {
      st.id = ""; st.ses = null; st.sig = ""; thread.innerHTML = ""; st.painted = {};
      if (st.polling) { stopPoll(); st.polling = false; }
      stopChatStream();
      if ($("#rc-sep", sec)) $("#rc-sep", sec).hidden = true;
      showErr(""); sync();
      if (o.onReset) o.onReset();
    };
    // o.onGone: the session was deleted elsewhere (a read or a send said 404). Nothing more
    // is sent or polled for it; the page decides what to show (the text typed stays).
    var gone = function () {
      if (st.gone) return;
      st.gone = true; showErr("");
      if (st.polling) { stopPoll(); st.polling = false; }
      stopChatStream(); sync(); o.onGone();
    };
    // lost: an action on the page found the session deleted: the same as a read saying so
    var lost = function () { if (!document.contains(sec) || !st.id) return; st.sig = ""; if (o.onGone) gone(); else reset(); };
    form.addEventListener("submit", function (e) {
      e.preventDefault();
      var v = ta.value.trim();
      if (!v || busy() || st.gone) return;
      if (new Blob([v]).size > 16384) { showErr(T("rc.err_too_long")); return; }
      showErr(""); st.sending = true; sync();
      var made = null;
      (st.id ? Promise.resolve({ id: st.id }) : o.create(modeSel ? modeSel.value : undefined, effSel ? effSel.value : undefined).then(function (s) { made = s; return s; })).then(function (s) {
        st.id = s.id;
        return api("/api/chat-sessions/" + enc(s.id) + "/turns", { method: "POST", body: { message: v } });
      }).then(function () {
        ta.value = ""; draftClear(key); fit();
        if (o.onSent && o.onSent({ id: st.id })) return;
        return load().then(function () { var last = thread.lastElementChild; if (last && last.scrollIntoView) last.scrollIntoView({ block: "nearest" }); });
      }).catch(function (e) {
        if (made && o.dropEmpty) { api("/api/chat-sessions/" + enc(made.id), { method: "DELETE" }).catch(function () {}); st.id = ""; }
        if (e.auth || !document.contains(sec)) return;
        if (e.status === 404 && !made) { if (o.onGone) gone(); else reset(); return; }
        showErr(rcErrText(e));
        if (e.data && e.data.code === "busy") load();
      }).then(function () { st.sending = false; if (document.contains(sec)) sync(); });
    });
    ta.addEventListener("input", function () { fit(); showErr(""); draftSave(key, ta.value); sync(); });
    // set the overflowing conversation aside; the next message starts a new one
    sec.addEventListener("click", function (e) {
      var b = e.target.closest && e.target.closest("[data-rc-fresh]");
      if (!b || b.disabled || !st.id || busy() || st.gone) return;
      b.disabled = true; showErr("");
      api("/api/chat-sessions/" + enc(st.id) + "/fresh-context", { method: "POST" }).then(function (x) {
        if (!document.contains(sec)) return;
        st.ses = Object.assign(st.ses || {}, { context_reset: !!(x && x.context_reset) }); st.sig = "";
        toast(T("rc.ctx_done")); sync(); ta.focus();
      }).catch(function (e) {
        if (b.isConnected) b.disabled = false;
        if (e.auth || !document.contains(sec)) return;
        if (rcGone404(e)) { lost(); return; }
        showErr(rcErrText(e));
        if (e.data && e.data.code === "busy") load();
      });
    });
    // changing the level: saved on the session (the next turn uses it); 可执行命令 on a
    // machine without a system sandbox explains itself once first
    if (modeSel) modeSel.addEventListener("change", function () {
      var v = modeSel.value, prev = (st.ses && st.ses.permission_mode) || modeSel._prev || "read";
      showErr("");
      (v === "exec" ? sandboxInfo().then(function (sb) { return execFirstUse(sb); }) : Promise.resolve(true)).then(function (ok) {
        if (!ok) { paintMode(prev); return; }
        paintMode(v); sync();
        if (!st.id) { modeSel._prev = v; return; }
        return api("/api/chat-sessions/" + enc(st.id) + "/mode", { method: "PUT", body: { mode: v } }).then(function (x) { st.ses = Object.assign(st.ses || {}, { permission_mode: x.permission_mode }); modeSel._prev = v; toast(T("rc.mode_saved", { m: T("rn." + v) })); })
          .catch(function (e) { paintMode(prev); if (rcGone404(e)) { lost(); return; } sync(); showErr(rcErrText(e)); });
      });
    });
    paintMode();
    // changing the effort: saved on the session like the level (the next turn uses
    // it); before the first send it only goes with the create request
    if (effSel) effSel.addEventListener("change", function () {
      var v = effSel.value, prev = st.ses && typeof st.ses.effort === "string" ? st.ses.effort : effSel._prev || "";
      showErr(""); paintEffort(v);
      if (!st.id) { effSel._prev = v; return; }
      effBusy = true;
      api("/api/chat-sessions/" + enc(st.id) + "/effort", { method: "PUT", body: { effort: v } }).then(function (x) {
        st.ses = Object.assign(st.ses || {}, { effort: x.effort || "" }); effSel._prev = v;
        toast(T("rc.effort_saved", { e: T("rc.effort_" + (v || "auto")) }));
      }).catch(function (e) { paintEffort(prev); if (rcGone404(e)) lost(); else showErr(rcErrText(e)); }).then(function () { effBusy = false; if (document.contains(sec)) sync(); });
    });
    paintEffort(effSel ? effSel.value : "");
    // a web font that arrives later changes the text width
    if (document.fonts && document.fonts.ready) document.fonts.ready.then(function () { if (document.contains(sec)) { rcFitSelect(modeSel); rcFitSelect(effSel); } });
    var rcTurnOf = function (el) {
      var art = el && el.closest && el.closest(".rc-turn");
      return (st.ses && st.ses.turn_list || []).filter(function (x) { return art && String(x.index) === art.getAttribute("data-turn"); })[0];
    };
    // Hover / focus starts the check so the button can be marked before a
    // click; load() / paint() never fetch, so the poll stays light.
    var prefetch = function (e) {
      var u = e.target.closest && e.target.closest("[data-rc-undo]");
      if (!u || u.disabled || !st.ses) return;
      var turn = rcTurnOf(u);
      if (turn && turn.run_id) rcLoadUndoCheck(turn.run_id, u, false).then(function (x) {
        if (document.contains(u)) applyTurnUndoCheck(u, x || {});
      }).catch(function () {});
    };
    thread.addEventListener("pointerover", prefetch);
    thread.addEventListener("focusin", prefetch);
    thread.addEventListener("click", function (e) {
      var c = e.target.closest("[data-rc-copy]"), s = e.target.closest("[data-rc-stop]"), u = e.target.closest("[data-rc-undo]");
      if (c && st.ses) { var t = (st.ses.turn_list || []).filter(function (x) { return String(x.index) === c.getAttribute("data-rc-copy"); })[0]; if (t) copyText(t.answer || "").catch(fail); }
      if (s) { s.disabled = true; stopRun(s.getAttribute("data-rc-stop"), s.getAttribute("data-st")).then(function () { load(); }).catch(function (x) { s.disabled = false; fail(x); }); }
      if (u && !u.disabled && st.ses) {
        var turn = rcTurnOf(u);
        if (turn) rcUndoTurn(turn, st.ses.workspace_dir || "", u.getAttribute("data-rc-undo") === "redo", u, load);
      }
    });
    sync();
    if (o.pre) { st.sig = o.pre.sig || ""; st.sigId = st.id; turnsOf(o.pre).forEach(function (t) { st.painted[t.index] = rcTurnHtml(t); }); paint(o.pre); } else load();
    // lost / isGone: for the page's own buttons (删除, 存为任务, 能力 …) whose answers may
    // be the first to find the session deleted, or come back after it was
    return { load: load, lost: lost, isGone: function () { return !!st.gone; } };
  }
