(() => {
  const token = new URLSearchParams(location.search).get("token") || "";
  const LAST_CONV_KEY = "divvy.last_conversation";
  const state = {
    backends: [],
    defaultBackend: "auto",
    workdir: "",
    conversations: [],
    current: null,
    settings: { goal_max_rounds: 30 },
    poll: null,
    pollError: "",
    browsePath: "",
    query: "",
    atBottom: true,
    copiedId: "",
    checkinPoll: null,
    checkinResultShown: false,
    loopPoll: null,
    platform: "",
  };

  const $ = (id) => document.getElementById(id);
  const els = {
    list: $("conv-list"),
    title: $("chat-title"),
    meta: $("chat-meta"),
    actions: $("head-actions"),
    backend: $("backend-select"),
    abort: $("btn-abort"),
    rename: $("btn-rename"),
    exportBtn: $("btn-export"),
    search: $("conv-search"),
    banners: $("banners"),
    transcript: $("transcript"),
    composer: $("composer"),
    text: $("composer-text"),
    hint: $("composer-hint"),
    send: $("btn-send"),
    modalNew: $("modal-new"),
    modalSettings: $("modal-settings"),
    modalRename: $("modal-rename"),
    modalCheckin: $("modal-checkin"),
    checkinList: $("checkin-list"),
    checkinSummary: $("checkin-summary"),
    checkinError: $("checkin-error"),
    checkinStart: $("btn-checkin-start"),
    checkinCloseRunning: $("checkin-close-running"),
    modalLoop: $("modal-loop-gemini"),
    loopPrompt: $("loop-prompt"),
    loopTimes: $("loop-times"),
    loopCommitEvery: $("loop-commit-every"),
    loopCommitPrompt: $("loop-commit-prompt"),
    loopNewSessionEvery: $("loop-new-session-every"),
    loopConversation: $("loop-conversation"),
    loopSummary: $("loop-summary"),
    loopError: $("loop-error"),
    loopLog: $("loop-log"),
    loopStart: $("btn-loop-start"),
    loopStop: $("btn-loop-stop"),
    renameTitle: $("rename-title"),
    renameError: $("rename-error"),
    newTitle: $("new-title"),
    newPath: $("new-path"),
    newBackend: $("new-backend"),
    newError: $("new-error"),
    browser: $("browser"),
    browsePath: $("browse-path"),
    browseEntries: $("browse-entries"),
    folderName: $("new-folder-name"),
    goalMax: $("goal-max"),
    settingsError: $("settings-error"),
  };

  async function api(path, opts = {}) {
    const url = new URL(path, location.origin);
    const headers = Object.assign({ Accept: "application/json" }, opts.headers || {});
    if (token) headers.Authorization = "Bearer " + token;
    if (opts.body && !headers["Content-Type"]) headers["Content-Type"] = "application/json";
    const res = await fetch(url, Object.assign({}, opts, { headers }));
    const text = await res.text();
    let data = {};
    if (text) {
      try { data = JSON.parse(text); } catch { data = { error: text }; }
    }
    if (!res.ok) {
      throw new Error(data.error || ("请求失败（" + res.status + "）"));
    }
    return data;
  }

  function groupByDir(list) {
    const groups = new Map();
    for (const c of list) {
      const key = c.workdir || "（未设置目录）";
      if (!groups.has(key)) groups.set(key, []);
      groups.get(key).push(c);
    }
    return groups;
  }

  function filteredConversations() {
    const q = state.query.trim().toLowerCase();
    if (!q) return state.conversations;
    return state.conversations.filter((c) => {
      const haystack = [c.title, c.id, c.workdir, c.backend, c.backend_auto ? "auto" : ""]
        .map((v) => String(v == null ? "" : v).toLowerCase());
      return haystack.some((v) => v.indexOf(q) >= 0);
    });
  }

  function renderList() {
    const groups = groupByDir(filteredConversations());
    const parts = [];
    for (const [dir, items] of groups) {
      parts.push('<div class="dir-group"><div class="dir-name">' + escapeText(dir) + "</div>");
      for (const c of items) {
        const active = state.current && state.current.id === c.id;
        const running = c.run_phase === "running";
        parts.push(
          '<div class="conv-item' + (active ? " active" : "") + '" data-id="' + escapeAttr(c.id) + '">' +
            (running ? '<span class="dot" title="执行中"></span>' : "") +
            '<span class="title">' + escapeText(c.title || c.id) + "</span>" +
            '<span class="badge">' + escapeText(c.backend_auto ? "auto/" + (c.backend || "") : (c.backend || "")) + "</span>" +
            '<button type="button" class="del" data-del="' + escapeAttr(c.id) + '" title="删除">×</button>' +
          "</div>"
        );
      }
      parts.push("</div>");
    }
    if (!parts.length) {
      const msg = state.query.trim() ? "没有匹配的对话。" : "还没有对话。";
      els.list.innerHTML = '<p class="muted" style="padding:8px">' + msg + "</p>";
      return;
    }
    els.list.innerHTML = parts.join("");
  }

  function fillBackendSelects() {
    const opts = ['<option value="auto">auto（自动挑选）</option>'];
    for (const b of state.backends) {
      const mark = b.available ? "" : "（不可用）";
      opts.push('<option value="' + escapeAttr(b.name) + '">' + escapeText(b.name + mark) + "</option>");
    }
    const html = opts.join("");
    els.newBackend.innerHTML = html;
    els.backend.innerHTML = html;
    els.newBackend.value = state.defaultBackend || "auto";
  }

  function renderBanners(c) {
    const bits = [];
    if (state.pollError) bits.push('<div class="banner error" id="poll-error">' + escapeText(state.pollError) + "</div>");
    if (c && c.share_warning) bits.push('<div class="banner warn">' + escapeText(c.share_warning) + "</div>");
    if (c && c.goal && (c.goal.active || c.goal.status)) {
      const g = c.goal;
      const line = g.active
        ? "Goal 进行中：第 " + g.round + "/" + g.max_rounds + " 轮 · " + (g.objective || "")
        : "Goal " + g.status + (g.last_reason ? " · " + g.last_reason : "");
      bits.push('<div class="banner goal">' + escapeText(line) + "</div>");
    }
    if (c && c.run_phase === "running" && c.backend_stage) {
      bits.push('<div class="banner info">' + escapeText(c.backend_stage) + "</div>");
    }
    if (c && c.context_note) bits.push('<div class="banner info">' + escapeText(c.context_note) + "</div>");
    els.banners.innerHTML = bits.join("");
  }

  function roleLabel(m) {
    if (m.role === "user") return "你";
    if (m.role === "assistant") return "执行者";
    if (m.kind === "run_started") return "状态";
    if (m.kind === "run_finished") return "结果";
    return "系统";
  }

  function renderMessages(c) {
    if (!c) {
      els.transcript.innerHTML = $("empty-state")
        ? $("empty-state").outerHTML
        : '<div class="empty" id="empty-state"><h2>先选一个项目目录，再开始对话</h2><p>divvy 持有上层会话，并把请求交给外部 Agent 应用窗口执行。</p></div>';
      $("btn-new-empty") && $("btn-new-empty").addEventListener("click", openNew);
      return;
    }
    const msgs = c.messages || [];
    const parts = [];
    for (const m of msgs) {
      parts.push(renderMsg(m));
    }
    if (c.run_phase === "running" && (c.live_assistant_html || c.live_assistant)) {
      let liveBody;
      if (c.live_assistant_html) {
        liveBody = '<div class="body rich">' + sanitizeHTML(c.live_assistant_html) + "</div>";
      } else {
        liveBody = '<div class="body">' + escapeText(c.live_assistant || "") + "</div>";
      }
      parts.push(
        '<article class="msg assistant live"><div class="role">执行者（进行中）</div>' +
          liveBody + "</article>"
      );
    }
    const atBottom = state.atBottom;
    els.transcript.innerHTML = parts.join("") || '<p class="muted">还没有消息。在下方输入，或使用 /goal 启动验收循环。</p>';
    // Only follow the live tail when the user was already at the bottom.
    // Polling every 1.5s must not yank them back while reading history.
    if (atBottom) els.transcript.scrollTop = els.transcript.scrollHeight;
  }

  function formatTime(iso) {
    if (!iso) return "";
    const d = new Date(iso);
    if (isNaN(d.getTime())) return "";
    return d.toLocaleString("zh-CN", {
      month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", hour12: false,
    });
  }

  function renderMsg(m) {
    const cls = m.role === "assistant" ? "assistant" : m.role === "user" ? "user" : "system";
    let body;
    if (m.html) {
      body = '<div class="body rich">' + sanitizeHTML(m.html) + "</div>";
    } else {
      body = '<div class="body">' + escapeText(m.text || "") + "</div>";
    }
    const copyable = m.id && (m.text || m.html)
      ? '<button type="button" class="btn-copy" data-copy="' + escapeAttr(m.id) + '" title="复制这条消息">复制</button>'
      : "";
    const head = '<div class="msg-head"><span class="role">' + escapeText(roleLabel(m)) + "</span>" +
      '<span class="time">' + escapeText(formatTime(m.created_at)) + "</span>" + copyable + "</div>";
    return '<article class="msg ' + cls + '" data-msg="' + escapeAttr(m.id || "") + '">' + head + body + "</article>";
  }

  function renderChat() {
    const c = state.current;
    if (!c) {
      els.title.textContent = "选择或创建一个对话";
      els.meta.textContent = "";
      els.actions.hidden = true;
      els.composer.hidden = true;
      renderBanners(null);
      renderMessages(null);
      return;
    }
    els.title.textContent = c.title || c.id;
    const auto = c.backend_auto ? "auto → " : "";
    els.meta.textContent = (c.workdir || "") + " · " + auto + (c.backend || "");
    els.actions.hidden = false;
    els.composer.hidden = false;
    const want = c.backend_auto ? "auto" : (c.backend || "");
    if ([...els.backend.options].some((o) => o.value === want)) els.backend.value = want;
    const running = c.run_phase === "running";
    els.abort.hidden = !running;
    els.backend.disabled = running;
    els.send.disabled = running;
    els.text.disabled = running;
    els.hint.textContent = running ? "底层 Agent 正在执行本轮…" : "";
    renderBanners(c);
    renderMessages(c);
  }

  async function loadAll() {
    const [backends, settings, convs] = await Promise.all([
      api("/api/backends"),
      api("/api/settings"),
      api("/api/conversations"),
    ]);
    state.backends = backends.backends || [];
    state.platform = backends.platform || "";
    state.defaultBackend = backends.default || "auto";
    state.workdir = backends.workdir || "";
    state.settings = settings;
    state.conversations = convs.conversations || [];
    fillBackendSelects();
    els.goalMax.value = settings.goal_max_rounds || 30;
    if (!els.newPath.value && state.workdir) els.newPath.value = state.workdir;
    renderList();
  }

  function rememberConv(id) {
    try {
      if (id) localStorage.setItem(LAST_CONV_KEY, id);
      else localStorage.removeItem(LAST_CONV_KEY);
    } catch (_) {}
  }

  function lastRememberedConv() {
    try { return localStorage.getItem(LAST_CONV_KEY) || ""; }
    catch (_) { return ""; }
  }

  async function selectConv(id, { quiet } = {}) {
    if (!id) return;
    const switching = !state.current || state.current.id !== id;
    if (switching) state.atBottom = true;
    const c = await api("/api/conversations/" + encodeURIComponent(id));
    state.current = c;
    state.pollError = "";
    const i = state.conversations.findIndex((x) => x.id === id);
    if (i >= 0) state.conversations[i] = c;
    else state.conversations.unshift(c);
    history.replaceState(null, "", withToken("#" + id));
    rememberConv(id);
    renderList();
    renderChat();
    setPolling(c.run_phase === "running");
    if (!quiet) els.text.focus();
  }

  function withToken(hash) {
    const u = new URL(location.href);
    if (token) u.searchParams.set("token", token);
    u.hash = hash || "";
    return u.pathname + u.search + u.hash;
  }

  function setPolling(on) {
    if (state.poll) {
      clearInterval(state.poll);
      state.poll = null;
    }
    if (on && state.current) {
      state.poll = setInterval(() => {
        if (!state.current) return;
        selectConv(state.current.id, { quiet: true }).catch((err) => {
          state.pollError = "轮询失败：" + (err && err.message ? err.message : "网络错误") + "。将自动重试。";
          renderBanners(state.current);
        });
      }, 1500);
    }
  }

  async function sendMessage(text) {
    if (!state.current || !text) return;
    els.send.disabled = true;
    try {
      const c = await api("/api/conversations/" + encodeURIComponent(state.current.id) + "/messages", {
        method: "POST",
        body: JSON.stringify({ text }),
      });
      state.current = c;
      state.atBottom = true;
      els.text.value = "";
      renderChat();
      renderList();
      setPolling(c.run_phase === "running");
    } catch (err) {
      els.hint.textContent = err.message;
    } finally {
      els.send.disabled = false;
    }
  }

  function openNew() {
    els.newError.hidden = true;
    els.newTitle.value = "";
    if (!els.newPath.value) els.newPath.value = state.workdir || "";
    els.newBackend.value = state.defaultBackend || "auto";
    els.browser.hidden = true;
    els.modalNew.hidden = false;
    els.newPath.focus();
  }

  function closeNew() { els.modalNew.hidden = true; }
  function closeSettings() { els.modalSettings.hidden = true; }
  function closeRename() { els.modalRename.hidden = true; }

  function openRename() {
    if (!state.current) return;
    els.renameError.hidden = true;
    els.renameTitle.value = state.current.title || "";
    els.modalRename.hidden = false;
    els.renameTitle.focus();
    els.renameTitle.select();
  }

  async function saveRename() {
    if (!state.current) return;
    const title = els.renameTitle.value.trim();
    els.renameError.hidden = true;
    if (!title) {
      els.renameError.textContent = "标题不能为空";
      els.renameError.hidden = false;
      return;
    }
    try {
      const c = await api("/api/conversations/" + encodeURIComponent(state.current.id), {
        method: "PATCH",
        body: JSON.stringify({ title }),
      });
      state.current = c;
      const i = state.conversations.findIndex((x) => x.id === c.id);
      if (i >= 0) state.conversations[i] = c;
      closeRename();
      renderChat();
      renderList();
    } catch (err) {
      els.renameError.textContent = err.message;
      els.renameError.hidden = false;
    }
  }

  async function exportConversation() {
    if (!state.current) return;
    const url = new URL("/api/conversations/" + encodeURIComponent(state.current.id) + "/export", location.origin);
    if (token) url.searchParams.set("token", token);
    try {
      const res = await fetch(url);
      if (!res.ok) throw new Error("导出失败（" + res.status + "）");
      const blob = await res.blob();
      const href = URL.createObjectURL(blob);
      const a = document.createElement("a");
      a.href = href;
      a.download = state.current.id + ".md";
      document.body.appendChild(a);
      a.click();
      a.remove();
      URL.revokeObjectURL(href);
    } catch (err) {
      els.hint.textContent = err.message;
    }
  }

  const CHECKIN_LABELS = {
    pending: "待签到",
    running: "进行中…",
    ok: "已签到",
    done: "今日已签到",
    warn: "未确认",
    skipped: "跳过",
    failed: "失败",
  };

  function checkinCandidates() {
    return state.backends.filter((b) => b.checkin);
  }

  function renderCheckinPicker() {
    const cands = checkinCandidates();
    state.checkinResultShown = false;
    els.checkinSummary.textContent = "";
    if (!cands.length) {
      els.checkinList.innerHTML = '<p class="muted">当前没有支持自动签到的执行者。</p>';
      els.checkinStart.disabled = true;
      return;
    }
    els.checkinStart.disabled = !cands.some((b) => b.available);
    els.checkinList.innerHTML = cands
      .map((b) => {
        const note = b.available ? "" : (b.reason || "不可用");
        return (
          '<label class="checkin-row' + (b.available ? "" : " disabled") + '">' +
          '<input type="checkbox" value="' + escapeAttr(b.name) + '"' +
          (b.available ? " checked" : " disabled") + ">" +
          '<span class="name">' + escapeText(b.name) + "</span>" +
          '<span class="state">' + escapeText(note) + "</span>" +
          "</label>"
        );
      })
      .join("");
  }

  async function openAccessibilitySettingsIfNeeded() {
    const required = state.platform === "darwin" && state.backends.some((b) =>
      b.checkin && !b.available && (b.reason || "").includes("辅助功能权限"));
    if (!required) return;
    try {
      await api("/api/accessibility-settings", { method: "POST" });
      els.checkinSummary.textContent =
        "已打开“辅助功能”设置。请勾选 divvy、启动 divvy 的终端或 osascript，完成后重新打开此面板。";
    } catch (err) {
      els.checkinError.textContent = "无法自动打开辅助功能设置：" + err.message;
      els.checkinError.hidden = false;
    }
  }

  async function refreshCheckinBackends() {
    const data = await api("/api/backends");
    state.backends = data.backends || [];
    state.platform = data.platform || "";
  }

  async function showCheckinPicker() {
    await refreshCheckinBackends();
    renderCheckinPicker();
    await openAccessibilitySettingsIfNeeded();
  }

  function renderCheckinJob(job) {
    const items = (job && job.items) || [];
    if (!items.length) {
      els.checkinSummary.textContent = "还没有签到记录。";
      return;
    }
    state.checkinResultShown = true;
    els.checkinList.innerHTML = items
      .map((it) => {
        const label = CHECKIN_LABELS[it.status] || it.status;
        const msg = it.message && it.status !== "running" ? " · " + it.message : "";
        let shot = "";
        if (it.screenshot) {
          // The evidence file is served behind the same token as every API.
          const src = it.screenshot + (token ? "?token=" + encodeURIComponent(token) : "");
          shot =
            '<a class="checkin-shot" href="' + escapeAttr(src) + '" target="_blank" rel="noopener">' +
            '<img src="' + escapeAttr(src) + '" alt="签到截图" loading="lazy">' +
            "</a>";
        }
        return (
          '<div class="checkin-row status-' + escapeAttr(it.status) + '">' +
          '<span class="name">' + escapeText(it.backend) + "</span>" +
          '<span class="state">' + escapeText(label + msg) + "</span>" +
          shot +
          "</div>"
        );
      })
      .join("");
    const done = items.filter((it) => it.status === "ok").length;
    const claimed = items.filter((it) => it.status === "done").length;
    const warn = items.filter((it) => it.status === "warn").length;
    const skipped = items.filter((it) => it.status === "skipped").length;
    const failed = items.filter((it) => it.status === "failed").length;
    const already = claimed ? "，今日已完成 " + claimed : "";
    els.checkinSummary.textContent = job.running
      ? "正在顺序签到…已完成 " + done + "/" + items.length
      : "本次签到结束：成功 " + done + already + "，未确认 " + warn + "，跳过 " + skipped + "，失败 " + failed;
    els.checkinStart.disabled = job.running;
    els.checkinStart.textContent = job.running ? "签到中…" : "再签一次";
  }

  function pollCheckin() {
    if (state.checkinPoll) {
      clearInterval(state.checkinPoll);
      state.checkinPoll = null;
    }
    state.checkinPoll = setInterval(async () => {
      try {
        const job = await api("/api/checkin");
        renderCheckinJob(job);
        if (!job.running) {
          clearInterval(state.checkinPoll);
          state.checkinPoll = null;
        }
      } catch (err) {
        clearInterval(state.checkinPoll);
        state.checkinPoll = null;
        els.checkinError.textContent = err.message;
        els.checkinError.hidden = false;
        els.checkinStart.disabled = false;
      }
    }, 1200);
  }

  async function openCheckin() {
    els.checkinError.hidden = true;
    els.checkinStart.textContent = "开始签到";
    els.checkinStart.disabled = false;
    els.modalCheckin.hidden = false;
    try {
      await refreshCheckinBackends();
    } catch (err) {
      els.checkinError.textContent = err.message;
      els.checkinError.hidden = false;
    }
    let job = null;
    try {
      job = await api("/api/checkin");
    } catch (err) {
      els.checkinError.textContent = err.message;
      els.checkinError.hidden = false;
    }
    if (job && job.items && job.items.length) {
      renderCheckinJob(job);
      if (job.running) pollCheckin();
    } else {
      renderCheckinPicker();
    }
    await openAccessibilitySettingsIfNeeded();
  }

  async function startCheckin() {
    // The button doubles as "back to the picker" after a finished run.
    if (state.checkinResultShown) {
      await showCheckinPicker();
      els.checkinStart.textContent = "开始签到";
      return;
    }
    els.checkinError.hidden = true;
    const picked = [...els.checkinList.querySelectorAll('input[type="checkbox"]:checked')]
      .map((el) => el.value);
    if (!picked.length) {
      els.checkinError.textContent = "请至少选择一个 Agent";
      els.checkinError.hidden = false;
      return;
    }
    els.checkinStart.disabled = true;
    try {
      const job = await api("/api/checkin", {
        method: "POST",
        body: JSON.stringify({
          backends: picked,
          close_running: els.checkinCloseRunning ? els.checkinCloseRunning.checked : true,
        }),
      });
      renderCheckinJob(job);
      pollCheckin();
    } catch (err) {
      els.checkinError.textContent = err.message;
      els.checkinError.hidden = false;
      els.checkinStart.disabled = false;
    }
  }

  // ---- Loop Gemini ----
  function stopLoopPoll() {
    if (state.loopPoll) {
      clearInterval(state.loopPoll);
      state.loopPoll = null;
    }
  }

  function renderLoopJob(job) {
    const lines = (job && job.log) || [];
    els.loopLog.hidden = !lines.length;
    els.loopLog.textContent = lines.join("\n");
    els.loopLog.scrollTop = els.loopLog.scrollHeight;
    const running = !!(job && job.running);
    els.loopStart.disabled = running;
    els.loopStart.textContent = running ? "循环中…" : "开始循环";
    els.loopStop.hidden = !running;
    els.loopPrompt.disabled = running;
    els.loopTimes.disabled = running;
    els.loopCommitEvery.disabled = running;
    els.loopCommitPrompt.disabled = running;
    els.loopNewSessionEvery.disabled = running;
    els.loopConversation.disabled = running;
    if (!job || (!job.id && !running)) {
      els.loopSummary.textContent = "尚未运行。";
      return;
    }
    const done = job.completed || 0;
    const total = job.loops || 0;
    let text = running
      ? "运行中 · 已发送 " + done + "/" + total + " 轮"
      : "已结束 · 共发送 " + done + "/" + total + " 轮";
    if (job.commit_every > 0) text += " · 每 " + job.commit_every + " 轮触发 Antigravity：\"" + (job.commit_prompt || "") + "\"";
    if (job.new_session_every > 0) text += " · 每 " + job.new_session_every + " 轮新开会话";
    if (job.prompt) text += " · 提示词：" + job.prompt;
    if (job.error) text += " · 错误：" + job.error;
    els.loopSummary.textContent = text;
  }

  function pollLoop() {
    stopLoopPoll();
    state.loopPoll = setInterval(async () => {
      try {
        const job = await api("/api/loop-gemini");
        renderLoopJob(job);
        if (!job.running) stopLoopPoll();
      } catch (err) {
        stopLoopPoll();
        els.loopError.textContent = err.message;
        els.loopError.hidden = false;
      }
    }, 1200);
  }

  async function openLoop() {
    els.loopError.hidden = true;
    els.loopStart.disabled = false;
    els.loopStart.textContent = "开始循环";
    els.modalLoop.hidden = false;
    if (!els.loopPrompt.value.trim()) {
      els.loopPrompt.value = "继续review系统玩法设计，然后修复问题";
    }
    if (!els.loopTimes.value) els.loopTimes.value = 30;
    if (!els.loopCommitEvery.value) els.loopCommitEvery.value = 5;
    if (!els.loopCommitPrompt.value.trim()) els.loopCommitPrompt.value = "本地有变更，提交推送git";
    if (!els.loopNewSessionEvery.value) els.loopNewSessionEvery.value = 3;
    try {
      const job = await api("/api/loop-gemini");
      renderLoopJob(job);
      if (job.running) pollLoop();
    } catch (err) {
      els.loopError.textContent = err.message;
      els.loopError.hidden = false;
    }
  }

  async function startLoop() {
    els.loopError.hidden = true;
    const prompt = els.loopPrompt.value.trim();
    if (!prompt) {
      els.loopError.textContent = "请填写提示词";
      els.loopError.hidden = false;
      return;
    }
    const loops = Number(els.loopTimes.value) || 30;
    els.loopStart.disabled = true;
    try {
      const job = await api("/api/loop-gemini", {
        method: "POST",
        body: JSON.stringify({
          prompt: prompt,
          loops: loops,
          commit_every: Number(els.loopCommitEvery.value) || 0,
          commit_prompt: els.loopCommitPrompt.value.trim(),
          new_session_every: Number(els.loopNewSessionEvery.value) || 0,
          conversation: els.loopConversation.value.trim(),
        }),
      });
      renderLoopJob(job);
      pollLoop();
    } catch (err) {
      els.loopError.textContent = err.message;
      els.loopError.hidden = false;
      els.loopStart.disabled = false;
    }
  }

  async function stopLoop() {
    els.loopError.hidden = true;
    els.loopStop.disabled = true;
    try {
      const job = await api("/api/loop-gemini", { method: "DELETE" });
      renderLoopJob(job);
      pollLoop();
    } catch (err) {
      els.loopError.textContent = err.message;
      els.loopError.hidden = false;
    } finally {
      els.loopStop.disabled = false;
    }
  }

  async function browse(path) {
    const q = path ? "?path=" + encodeURIComponent(path) : "";
    const data = await api("/api/browse" + q);
    state.browsePath = data.path;
    els.browsePath.textContent = data.path;
    els.btnParent = $("btn-parent");
    $("btn-parent").disabled = !data.parent;
    $("btn-parent").dataset.parent = data.parent || "";
    const entries = data.entries || [];
    els.browseEntries.innerHTML = entries.length
      ? entries.map((e) => '<button type="button" data-path="' + escapeAttr(e.path) + '">' + escapeText(e.name) + "</button>").join("")
      : '<p class="muted">（没有子目录）</p>';
    els.browser.hidden = false;
  }

  async function createConversation() {
    els.newError.hidden = true;
    let path = els.newPath.value.trim();
    if (!path) {
      els.newError.textContent = "请选择项目目录";
      els.newError.hidden = false;
      return;
    }
    try {
      const ensured = await api("/api/directories", { method: "POST", body: JSON.stringify({ path }) });
      path = ensured.path || path;
      const body = { workdir: path, backend: els.newBackend.value || "auto" };
      const title = els.newTitle.value.trim();
      if (title) body.title = title;
      const c = await api("/api/conversations", { method: "POST", body: JSON.stringify(body) });
      state.conversations.unshift(c);
      closeNew();
      await selectConv(c.id);
    } catch (err) {
      els.newError.textContent = err.message;
      els.newError.hidden = false;
    }
  }

  function escapeText(s) {
    return String(s == null ? "" : s)
      .replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;")
      .replace(/"/g, "&quot;");
  }
  function escapeAttr(s) { return escapeText(s); }

  const ALLOWED = {
    P: 1, BR: 1, HR: 1, DIV: 1, SPAN: 1, STRONG: 1, EM: 1, B: 1, I: 1, U: 1,
    CODE: 1, PRE: 1, BLOCKQUOTE: 1, UL: 1, OL: 1, LI: 1,
    H1: 1, H2: 1, H3: 1, H4: 1, H5: 1, H6: 1,
    TABLE: 1, THEAD: 1, TBODY: 1, TR: 1, TH: 1, TD: 1, IMG: 1, A: 1,
  };

  function sanitizeHTML(html) {
    const doc = new DOMParser().parseFromString("<div>" + html + "</div>", "text/html");
    const walk = (node) => {
      const children = Array.from(node.childNodes);
      for (const child of children) {
        if (child.nodeType === 1) {
          const tag = child.tagName;
          if (!ALLOWED[tag]) {
            child.replaceWith(...Array.from(child.childNodes));
            continue;
          }
          for (const attr of Array.from(child.attributes)) {
            const name = attr.name.toLowerCase();
            const val = attr.value || "";
            if (name.startsWith("on") || name === "style") {
              child.removeAttribute(attr.name);
              continue;
            }
            if (tag === "A" && name === "href") {
              if (!/^(https?:|mailto:)/i.test(val)) child.removeAttribute(attr.name);
              else {
                child.setAttribute("target", "_blank");
                child.setAttribute("rel", "noopener noreferrer");
              }
              continue;
            }
            if (tag === "IMG" && name === "src") {
              // Keep inline bitmaps from CDP screenshots; SVG can carry scripts.
              if (!/^(https?:|data:image\/(?:png|jpe?g|gif|webp|bmp);base64,)/i.test(val)) {
                child.removeAttribute(attr.name);
              }
              continue;
            }
            if (name === "class" || name === "alt" || name === "title" || name === "colspan" || name === "rowspan") continue;
            child.removeAttribute(attr.name);
          }
          walk(child);
        } else if (child.nodeType === 8) {
          child.remove();
        }
      }
    };
    walk(doc.body);
    return doc.body.innerHTML;
  }

  $("btn-new").addEventListener("click", openNew);
  $("btn-new-empty") && $("btn-new-empty").addEventListener("click", openNew);
  $("btn-new-cancel").addEventListener("click", closeNew);
  $("btn-new-create").addEventListener("click", createConversation);
  $("btn-browse").addEventListener("click", () => {
    browse(els.newPath.value.trim() || state.workdir || "").catch((err) => {
      els.newError.textContent = err.message;
      els.newError.hidden = false;
    });
  });
  $("btn-parent").addEventListener("click", (e) => {
    const p = e.currentTarget.dataset.parent;
    if (p) browse(p).catch((err) => { els.newError.textContent = err.message; els.newError.hidden = false; });
  });
  $("btn-use-dir").addEventListener("click", () => {
    if (state.browsePath) els.newPath.value = state.browsePath;
  });
  $("btn-mkdir").addEventListener("click", async () => {
    const name = els.folderName.value.trim();
    if (!name) return;
    try {
      const created = await api("/api/directories", {
        method: "POST",
        body: JSON.stringify({ parent: state.browsePath || els.newPath.value, name }),
      });
      els.folderName.value = "";
      els.newPath.value = created.path;
      await browse(created.path);
    } catch (err) {
      els.newError.textContent = err.message;
      els.newError.hidden = false;
    }
  });
  els.browseEntries.addEventListener("click", (e) => {
    const btn = e.target.closest("button[data-path]");
    if (!btn) return;
    browse(btn.dataset.path).catch((err) => { els.newError.textContent = err.message; els.newError.hidden = false; });
  });

  $("btn-settings").addEventListener("click", () => {
    els.settingsError.hidden = true;
    els.goalMax.value = state.settings.goal_max_rounds || 30;
    els.modalSettings.hidden = false;
  });
  $("btn-checkin").addEventListener("click", () => {
    openCheckin().catch((err) => {
      els.checkinError.textContent = err.message;
      els.checkinError.hidden = false;
    });
  });
  $("btn-checkin-close").addEventListener("click", () => { els.modalCheckin.hidden = true; });
  els.checkinStart.addEventListener("click", startCheckin);
  $("btn-loop-gemini").addEventListener("click", () => {
    openLoop().catch((err) => {
      els.loopError.textContent = err.message;
      els.loopError.hidden = false;
    });
  });
  $("btn-loop-close").addEventListener("click", () => { els.modalLoop.hidden = true; });
  els.loopStart.addEventListener("click", startLoop);
  els.loopStop.addEventListener("click", stopLoop);
  $("btn-settings-cancel").addEventListener("click", closeSettings);
  $("btn-settings-save").addEventListener("click", async () => {
    const n = Number(els.goalMax.value);
    try {
      state.settings = await api("/api/settings", { method: "PUT", body: JSON.stringify({ goal_max_rounds: n }) });
      closeSettings();
    } catch (err) {
      els.settingsError.textContent = err.message;
      els.settingsError.hidden = false;
    }
  });

  els.list.addEventListener("click", async (e) => {
    const del = e.target.closest("[data-del]");
    if (del) {
      e.stopPropagation();
      const id = del.getAttribute("data-del");
      if (!id || !confirm("删除这个对话？工作区文件不会被删除。")) return;
      try {
        await api("/api/conversations/" + encodeURIComponent(id), { method: "DELETE" });
        state.conversations = state.conversations.filter((c) => c.id !== id);
        if (state.current && state.current.id === id) {
          state.current = null;
          setPolling(false);
          rememberConv("");
          history.replaceState(null, "", withToken(""));
          renderChat();
        } else if (lastRememberedConv() === id) {
          rememberConv("");
        }
        renderList();
      } catch (err) {
        alert(err.message);
      }
      return;
    }
    const item = e.target.closest("[data-id]");
    if (item) selectConv(item.getAttribute("data-id")).catch((err) => { els.hint.textContent = err.message; });
  });

  els.backend.addEventListener("change", async () => {
    if (!state.current) return;
    try {
      const c = await api("/api/conversations/" + encodeURIComponent(state.current.id) + "/backend", {
        method: "POST",
        body: JSON.stringify({ backend: els.backend.value }),
      });
      state.current = c;
      renderChat();
      renderList();
    } catch (err) {
      els.hint.textContent = err.message;
      const want = state.current.backend_auto ? "auto" : state.current.backend;
      if (want) els.backend.value = want;
    }
  });

  els.abort.addEventListener("click", async () => {
    if (!state.current) return;
    try {
      const c = await api("/api/conversations/" + encodeURIComponent(state.current.id) + "/abort", { method: "POST" });
      state.current = c;
      renderChat();
      setPolling(false);
    } catch (err) {
      els.hint.textContent = err.message;
    }
  });

  els.composer.addEventListener("submit", (e) => {
    e.preventDefault();
    sendMessage(els.text.value.trim());
  });
  els.text.addEventListener("keydown", (e) => {
    if (e.key === "Enter" && !e.shiftKey) {
      e.preventDefault();
      sendMessage(els.text.value.trim());
    }
  });

  [els.modalNew, els.modalSettings, els.modalRename, els.modalCheckin, els.modalLoop].forEach((m) => {
    m.addEventListener("click", (e) => { if (e.target === m) m.hidden = true; });
  });

  // Track whether the reader is following the live tail. Only auto-scroll
  // on re-render when they have not scrolled up to read earlier messages.
  els.transcript.addEventListener("scroll", () => {
    const el = els.transcript;
    state.atBottom = el.scrollHeight - el.scrollTop - el.clientHeight < 24;
  });

  async function copyText(text) {
    try {
      if (navigator.clipboard && window.isSecureContext) {
        await navigator.clipboard.writeText(text);
        return true;
      }
    } catch (_) { /* fall through to the legacy path */ }
    const ta = document.createElement("textarea");
    ta.value = text;
    ta.style.position = "fixed";
    ta.style.opacity = "0";
    document.body.appendChild(ta);
    ta.select();
    let ok = false;
    try { ok = document.execCommand("copy"); } catch (_) { ok = false; }
    ta.remove();
    return ok;
  }

  els.transcript.addEventListener("click", (e) => {
    const btn = e.target.closest("[data-copy]");
    if (!btn || !state.current) return;
    const id = btn.getAttribute("data-copy");
    const m = (state.current.messages || []).find((x) => x.id === id);
    if (!m) return;
    const text = m.text || (function strip(html) {
      const doc = new DOMParser().parseFromString(html, "text/html");
      return doc.body.textContent || "";
    })(m.html || "");
    copyText(text).then((ok) => {
      state.copiedId = id;
      btn.textContent = ok ? "已复制" : "复制失败";
      setTimeout(() => {
        if (state.copiedId === id) btn.textContent = "复制";
      }, 1500);
    });
  });

  els.search.addEventListener("input", () => {
    state.query = els.search.value || "";
    renderList();
  });

  els.rename.addEventListener("click", openRename);
  els.exportBtn.addEventListener("click", exportConversation);
  $("btn-rename-cancel").addEventListener("click", closeRename);
  $("btn-rename-save").addEventListener("click", saveRename);
  els.renameTitle.addEventListener("keydown", (e) => {
    if (e.key === "Enter") { e.preventDefault(); saveRename(); }
  });

  document.addEventListener("keydown", (e) => {
    if (e.key === "Escape") {
      els.modalNew.hidden = true;
      els.modalSettings.hidden = true;
      els.modalRename.hidden = true;
      els.modalCheckin.hidden = true;
      els.modalLoop.hidden = true;
      els.browser.hidden = true;
      return;
    }
    // Ctrl/Meta+Enter sends from anywhere in the composer including modals.
    if ((e.ctrlKey || e.metaKey) && e.key === "Enter") {
      if (!els.modalNew.hidden || !els.modalSettings.hidden || !els.modalRename.hidden || !els.modalCheckin.hidden || !els.modalLoop.hidden) return;
      if (!els.composer.hidden) {
        e.preventDefault();
        sendMessage(els.text.value.trim());
      }
    }
  });

  async function restoreSession() {
    const fromHash = location.hash.replace(/^#/, "");
    const candidate = fromHash || lastRememberedConv();
    if (!candidate) return;
    try {
      await selectConv(candidate, { quiet: true });
    } catch (err) {
      if (fromHash || lastRememberedConv() === candidate) {
        rememberConv("");
        history.replaceState(null, "", withToken(""));
      }
      // Deleted or missing conversation: stay on empty state.
    }
  }

  loadAll().then(() => restoreSession()).catch((err) => {
    els.transcript.innerHTML = '<div class="empty"><h2>无法连接本地服务</h2><p>' + escapeText(err.message) + "</p></div>";
  });
})();
