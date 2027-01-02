(() => {
  const token = new URLSearchParams(location.search).get("token") || "";
  const state = {
    backends: [],
    platform: "",
    checkinPoll: null,
    checkinResultShown: false,
    loopPoll: null,
    dumatePoll: null,
  };

  const $ = (id) => document.getElementById(id);
  const els = {
    loadError: $("load-error"),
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
    modalLoopDumate: $("modal-loop-dumate"),
    dumatePrompt: $("dumate-prompt"),
    dumateTimes: $("dumate-times"),
    dumateSummary: $("dumate-summary"),
    dumateError: $("dumate-error"),
    dumateLog: $("dumate-log"),
    dumateStart: $("btn-dumate-start"),
    dumateStop: $("btn-dumate-stop"),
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

  function escapeText(s) {
    return String(s == null ? "" : s)
      .replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;")
      .replace(/"/g, "&quot;");
  }
  function escapeAttr(s) { return escapeText(s); }

  async function loadBackends() {
    const data = await api("/api/backends");
    state.backends = data.backends || [];
    state.platform = data.platform || "";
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
    await loadBackends();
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
      els.loopPrompt.value = "继续review整个游戏，然后修复问题";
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

  // ---- Loop DuMate ----
  const DUMATE_DEFAULT_PROMPT = "继续迭代这个项目，目标是完整实现JavaScript";

  function stopDumatePoll() {
    if (state.dumatePoll) {
      clearInterval(state.dumatePoll);
      state.dumatePoll = null;
    }
  }

  function renderDumateJob(job) {
    const lines = (job && job.log) || [];
    els.dumateLog.hidden = !lines.length;
    els.dumateLog.textContent = lines.join("\n");
    els.dumateLog.scrollTop = els.dumateLog.scrollHeight;
    const running = !!(job && job.running);
    els.dumateStart.disabled = running;
    els.dumateStart.textContent = running ? "循环中…" : "开始循环";
    els.dumateStop.hidden = !running;
    els.dumatePrompt.disabled = running;
    els.dumateTimes.disabled = running;
    if (!job || (!job.id && !running)) {
      els.dumateSummary.textContent = "尚未运行。";
      return;
    }
    const done = job.completed || 0;
    const total = job.loops || 0;
    let text = running
      ? "运行中 · 已发送 " + done + "/" + total + " 轮"
      : "已结束 · 共发送 " + done + "/" + total + " 轮";
    if (job.prompt) text += " · 提示词：" + job.prompt;
    if (job.error) text += " · 错误：" + job.error;
    els.dumateSummary.textContent = text;
  }

  function pollDumate() {
    stopDumatePoll();
    state.dumatePoll = setInterval(async () => {
      try {
        const job = await api("/api/loop-dumate");
        renderDumateJob(job);
        if (!job.running) stopDumatePoll();
      } catch (err) {
        stopDumatePoll();
        els.dumateError.textContent = err.message;
        els.dumateError.hidden = false;
      }
    }, 1200);
  }

  async function openDumateLoop() {
    els.dumateError.hidden = true;
    els.dumateStart.disabled = false;
    els.dumateStart.textContent = "开始循环";
    els.modalLoopDumate.hidden = false;
    if (!els.dumatePrompt.value.trim()) {
      els.dumatePrompt.value = DUMATE_DEFAULT_PROMPT;
    }
    if (!els.dumateTimes.value) els.dumateTimes.value = 30;
    try {
      const job = await api("/api/loop-dumate");
      renderDumateJob(job);
      if (job.running) pollDumate();
    } catch (err) {
      els.dumateError.textContent = err.message;
      els.dumateError.hidden = false;
    }
  }

  async function startDumateLoop() {
    els.dumateError.hidden = true;
    const prompt = els.dumatePrompt.value.trim();
    if (!prompt) {
      els.dumateError.textContent = "请填写提示词";
      els.dumateError.hidden = false;
      return;
    }
    const loops = Number(els.dumateTimes.value) || 30;
    els.dumateStart.disabled = true;
    try {
      const job = await api("/api/loop-dumate", {
        method: "POST",
        body: JSON.stringify({
          prompt: prompt,
          loops: loops,
        }),
      });
      renderDumateJob(job);
      pollDumate();
    } catch (err) {
      els.dumateError.textContent = err.message;
      els.dumateError.hidden = false;
      els.dumateStart.disabled = false;
    }
  }

  async function stopDumateLoop() {
    els.dumateError.hidden = true;
    els.dumateStop.disabled = true;
    try {
      const job = await api("/api/loop-dumate", { method: "DELETE" });
      renderDumateJob(job);
      pollDumate();
    } catch (err) {
      els.dumateError.textContent = err.message;
      els.dumateError.hidden = false;
    } finally {
      els.dumateStop.disabled = false;
    }
  }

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
  $("btn-loop-dumate").addEventListener("click", () => {
    openDumateLoop().catch((err) => {
      els.dumateError.textContent = err.message;
      els.dumateError.hidden = false;
    });
  });
  $("btn-dumate-close").addEventListener("click", () => { els.modalLoopDumate.hidden = true; });
  els.dumateStart.addEventListener("click", startDumateLoop);
  els.dumateStop.addEventListener("click", stopDumateLoop);

  [els.modalCheckin, els.modalLoop, els.modalLoopDumate].forEach((m) => {
    m.addEventListener("click", (e) => { if (e.target === m) m.hidden = true; });
  });

  document.addEventListener("keydown", (e) => {
    if (e.key === "Escape") {
      els.modalCheckin.hidden = true;
      els.modalLoop.hidden = true;
      els.modalLoopDumate.hidden = true;
    }
  });

  loadBackends().catch((err) => {
    els.loadError.textContent = "无法连接本地服务：" + err.message;
    els.loadError.hidden = false;
  });
})();
