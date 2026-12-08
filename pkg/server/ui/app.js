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
  };

  const $ = (id) => document.getElementById(id);
  const els = {
    list: $("conv-list"),
    title: $("chat-title"),
    meta: $("chat-meta"),
    actions: $("head-actions"),
    backend: $("backend-select"),
    abort: $("btn-abort"),
    banners: $("banners"),
    transcript: $("transcript"),
    composer: $("composer"),
    text: $("composer-text"),
    hint: $("composer-hint"),
    send: $("btn-send"),
    modalNew: $("modal-new"),
    modalSettings: $("modal-settings"),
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

  function renderList() {
    const groups = groupByDir(state.conversations);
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
      els.list.innerHTML = '<p class="muted" style="padding:8px">还没有对话。</p>';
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
    els.transcript.innerHTML = parts.join("") || '<p class="muted">还没有消息。在下方输入，或使用 /goal 启动验收循环。</p>';
    els.transcript.scrollTop = els.transcript.scrollHeight;
  }

  function renderMsg(m) {
    const cls = m.role === "assistant" ? "assistant" : m.role === "user" ? "user" : "system";
    let body;
    if (m.html) {
      body = '<div class="body rich">' + sanitizeHTML(m.html) + "</div>";
    } else {
      body = '<div class="body">' + escapeText(m.text || "") + "</div>";
    }
    return '<article class="msg ' + cls + '"><div class="role">' + escapeText(roleLabel(m)) + "</div>" + body + "</article>";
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
              else child.setAttribute("target", "_blank");
              continue;
            }
            if (tag === "IMG" && name === "src") {
              if (!/^(https?:|data:image\/)/i.test(val)) child.removeAttribute(attr.name);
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

  [els.modalNew, els.modalSettings].forEach((m) => {
    m.addEventListener("click", (e) => { if (e.target === m) m.hidden = true; });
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
