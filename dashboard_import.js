/* Optional Excel importer. Kept separate from the dashboard's embedded page. */
(() => {
  "use strict";
  if (window.__npuImportUI) return;
  window.__npuImportUI = true;

  function initialize() {
    const deviceHeader = document.querySelector("#dev-overlay .mhead");
    if (!deviceHeader || document.getElementById("npu-import-overlay")) return;
    const launch = document.createElement("button");
    launch.type = "button";
    launch.id = "npu-import-open";
    launch.className = "mini ghost";
    launch.textContent = "导入表格";
    deviceHeader.insertBefore(launch, deviceHeader.lastElementChild);

    const overlay = document.createElement("div");
    overlay.id = "npu-import-overlay";
    overlay.hidden = true;
    overlay.innerHTML = `
      <section class="npu-import-dialog" role="dialog" aria-modal="true" aria-labelledby="npu-import-title">
        <div class="npu-import-head">
          <h2 id="npu-import-title">导入环境表</h2>
          <button type="button" class="mini ghost" id="npu-import-close">关闭</button>
        </div>
        <div class="npu-import-body">
          <p class="npu-import-intro">表头至少包含 <strong>IP、账号、密码</strong>，可增加备注和启用列。账号、密码请使用文本格式。</p>
          <form id="npu-import-form">
            <label class="npu-import-field npu-import-file">环境表
              <input id="npu-import-file" type="file" accept=".xlsx,.xlsm,.xls,.csv,.tsv" required>
              <span class="npu-import-hint">XLSX / XLSM / XLS / CSV / TSV，最大 10 MB</span>
            </label>
            <div class="npu-import-options">
              <label class="npu-import-field">工作表（可选）
                <input id="npu-import-sheet" type="text" placeholder="默认第一个工作表" autocomplete="off">
              </label>
              <label class="npu-import-field">表头行号
                <input id="npu-import-header" type="number" value="1" min="1" step="1" required>
              </label>
            </div>
            <details class="npu-import-advanced">
              <summary>连接选项</summary>
              <label class="npu-import-field">本机 SSH 私钥（可选）
                <input id="npu-import-key" type="text" placeholder="留空使用已有配置或自动探测" autocomplete="off">
              </label>
              <label class="npu-import-check"><input id="npu-import-skip" type="checkbox">已有免密登录，仅登记设备</label>
            </details>
            <p id="npu-import-auth-note" class="npu-import-note">导入时将使用表格密码配置本机已有公钥，写入目标账号的授权文件；免密验证成功后才登记设备。密码仅在内存中处理。</p>
            <div class="npu-import-actions">
              <button type="submit" class="ghost" id="npu-import-preview">校验并预览</button>
              <button type="button" id="npu-import-start" disabled>确认导入</button>
              <button type="button" class="ghost" id="npu-import-recover" hidden>恢复进度</button>
            </div>
          </form>
          <p id="npu-import-message" class="npu-import-message" role="status" aria-live="polite">选择表格后先预览，确认环境信息再导入。</p>
          <section id="npu-import-preview-area" hidden aria-labelledby="npu-import-preview-title">
            <h3 id="npu-import-preview-title">导入预览</h3>
            <p id="npu-import-summary" class="npu-import-hint"></p>
            <div class="npu-import-table-wrap"><table>
              <thead><tr><th>操作</th><th>IP</th><th>账号</th><th>备注</th><th>状态</th></tr></thead>
              <tbody id="npu-import-preview-rows"></tbody>
            </table></div>
          </section>
          <section id="npu-import-job-area" hidden aria-labelledby="npu-import-job-title">
            <h3 id="npu-import-job-title">导入进度</h3>
            <progress id="npu-import-progress" max="1" value="0" aria-label="导入进度"></progress>
            <p id="npu-import-progress-text" class="npu-import-hint"></p>
            <div class="npu-import-table-wrap"><table>
              <thead><tr><th>IP</th><th>账号</th><th>结果</th><th>说明</th></tr></thead>
              <tbody id="npu-import-result-rows"></tbody>
            </table></div>
          </section>
        </div>
        <div class="npu-import-foot">按 IP 合并，保留表格外的设备和面板设置，写入前自动备份。导入期间请避免同时修改设备。关闭此窗口后，已开始的任务仍会继续。</div>
      </section>`;
    document.body.appendChild(overlay);
    const element = name => document.getElementById("npu-import-" + name);
    const form = element("form");
    const fileInput = element("file");
    const previewButton = element("preview");
    const startButton = element("start");
    const recoverButton = element("recover");
    const state = {
      token: null, revision: 0, busy: null, jobId: null, jobState: null,
      timer: null, polling: false, uncertain: false, recoveryNotFound: false, refreshedJob: null,
      previousFocus: null,
    };
    const isRunning = () => state.jobId && state.jobState === "running";
    const showMessage = (message, error = false) => {
      element("message").textContent = message;
      element("message").classList.toggle("is-error", error);
    };
    function updateControls() {
      const locked = Boolean(state.busy || isRunning() || (state.uncertain && !state.recoveryNotFound));
      for (const input of form.querySelectorAll("input")) input.disabled = locked;
      previewButton.disabled = locked || !fileInput.files.length;
      previewButton.textContent = state.busy === "preview" ? "正在校验…" : "校验并预览";
      startButton.disabled = locked || state.uncertain || !state.token;
      startButton.textContent = state.busy === "start" ? "正在提交…" : "确认导入";
      recoverButton.hidden = !state.uncertain;
      recoverButton.disabled = Boolean(state.busy);
      launch.textContent = isRunning() || state.busy === "start" ? "导入表格 · 进行中" : "导入表格";
    }
    function open() {
      state.previousFocus = document.activeElement;
      overlay.hidden = false;
      element("close").focus();
      updateControls();
      if (isRunning()) pollJob();
    }
    function close() {
      overlay.hidden = true;
      clearTimeout(state.timer);
      state.timer = null;
      if (state.previousFocus && state.previousFocus.isConnected) state.previousFocus.focus();
    }
    function invalidate() {
      state.revision += 1;
      state.token = null;
      state.jobId = null;
      state.jobState = null;
      state.uncertain = false;
      state.recoveryNotFound = false;
      element("preview-area").hidden = true;
      element("job-area").hidden = true;
      element("preview-rows").replaceChildren();
      element("result-rows").replaceChildren();
      element("auth-note").textContent = element("skip").checked
        ? "仅登记设备，不安装或验证公钥。请确保表格账号已能从本机免密登录。密码仅在内存中处理。"
        : "导入时将使用表格密码配置本机已有公钥，写入目标账号的授权文件；免密验证成功后才登记设备。密码仅在内存中处理。";
      showMessage("表格或选项已更改，请重新校验并预览。");
      updateControls();
    }
    async function request(url, payload) {
      let response;
      let data;
      try {
        response = await fetch(url, {
          method: payload === undefined ? "GET" : "POST",
          cache: "no-store",
          credentials: "same-origin",
          ...(payload === undefined ? {} : {
            headers: {"Content-Type": "application/json"}, body: JSON.stringify(payload),
          }),
        });
        data = await response.json();
      } catch (_) {
        throw new Error("无法获取服务响应，请确认巡检服务仍在运行。");
      }
      if (!response.ok || !data || !data.ok) {
        const error = new Error(data && typeof data.message === "string" ? data.message : "导入请求失败，请检查表格和连接设置。");
        error.status = response.status;
        error.definite = response.status >= 400 && response.status < 500;
        throw error;
      }
      return data;
    }
    function tableRows(target, rows, values) {
      const fragment = document.createDocumentFragment();
      for (const row of rows) {
        const tr = document.createElement("tr");
        for (const value of values(row)) {
          const td = document.createElement("td");
          td.textContent = value == null ? "" : String(value);
          tr.appendChild(td);
        }
        fragment.appendChild(tr);
      }
      target.replaceChildren(fragment);
    }
    function toBase64(file) {
      return new Promise((resolve, reject) => {
        const reader = new FileReader();
        reader.onload = () => resolve(String(reader.result).split(",", 2)[1]);
        reader.onerror = () => reject(new Error("无法读取所选表格，请重新选择文件。"));
        reader.onabort = reader.onerror;
        reader.readAsDataURL(file);
      });
    }
    form.addEventListener("submit", async event => {
      event.preventDefault();
      if (state.busy || isRunning() || (state.uncertain && !state.recoveryNotFound)) return;
      const file = fileInput.files[0];
      if (!file) return showMessage("请先选择环境表。", true);
      if (file.size > 10 * 1024 * 1024) return showMessage("表格超过 10 MB，请精简后重新选择。", true);
      if (!/\.(xlsx|xlsm|xls|csv|tsv)$/i.test(file.name)) return showMessage("请选择 XLSX、XLSM、XLS、CSV 或 TSV 文件。", true);
      const headerRow = Number(element("header").value);
      if (!Number.isInteger(headerRow) || headerRow < 1) return showMessage("表头行号必须为正整数。", true);
      state.token = null;
      state.jobId = null;
      state.jobState = null;
      state.uncertain = false;
      state.recoveryNotFound = false;
      element("preview-area").hidden = true;
      element("job-area").hidden = true;
      state.busy = "preview";
      const revision = state.revision;
      updateControls();
      showMessage("正在读取并校验表格…");
      try {
        const data = await request("/api/import/preview", {
          filename: file.name, file_base64: await toBase64(file),
          sheet: element("sheet").value.trim() || null,
          header_row: headerRow, skip_key_install: element("skip").checked,
          ssh_key: element("key").value.trim() || null,
        });
        if (revision !== state.revision) return;
        if (!data.token || !data.job_id || !Array.isArray(data.rows)) throw new Error("导入预览响应不完整，请重新预览。");
        state.token = data.token;
        state.jobId = data.job_id;
        tableRows(element("preview-rows"), data.rows || [], row => [
          row.action === "add" ? "新增" : "更新", row.ip, row.ssh_user, row.label,
          row.enabled ? "启用" : "已屏蔽",
        ]);
        element("summary").textContent = `共 ${data.total} 台：新增 ${data.added} 台，更新 ${data.updated} 台。`;
        element("preview-area").hidden = false;
        showMessage("校验通过。请核对预览，10 分钟内确认导入。");
      } catch (error) {
        showMessage(error.message, true);
      } finally {
        state.busy = null;
        updateControls();
      }
    });
    startButton.addEventListener("click", async () => {
      if (!state.token || state.busy || isRunning() || state.uncertain) return;
      state.busy = "start";
      updateControls();
      showMessage("正在提交导入任务…");
      try {
        const data = await request("/api/import/start", {token: state.token});
        state.jobId = data.job_id || state.jobId;
        state.jobState = "running";
        state.token = null;
        element("job-area").hidden = false;
        showMessage("导入任务已开始，关闭窗口后仍会继续。");
      } catch (error) {
        // The server may have accepted the job before its response was lost.
        // Never resend a consumed token or permit a second installation here.
        state.uncertain = !error.definite;
        if (error.definite) {
          if (error.status === 409) {
            showMessage(error.message + " 可稍后再次确认导入。", true);
          } else {
            state.token = null;
            state.jobId = null;
            showMessage(error.message + " 请重新预览后再导入。", true);
          }
        } else {
          showMessage(error.message + " 提交结果尚未确认，请点击“恢复进度”，不要重复导入。", true);
        }
      } finally {
        state.busy = null;
        updateControls();
        if (isRunning() && !overlay.hidden) pollJob();
      }
    });
    recoverButton.addEventListener("click", async () => {
      if (state.busy || !state.jobId) return;
      state.busy = "recover";
      updateControls();
      try {
        const data = await request("/api/import/jobs/" + encodeURIComponent(state.jobId));
        state.jobState = data.state;
        state.token = null;
        state.uncertain = false;
        await renderJob(data);
      } catch (error) {
        state.recoveryNotFound = error.status === 404;
        showMessage(state.recoveryNotFound
          ? "暂未找到已提交任务。可稍后再次恢复进度，或重新校验并预览。"
          : error.message + " 尚未确认提交结果；可稍后再次恢复进度。", true);
      } finally {
        state.busy = null;
        updateControls();
        if (isRunning() && !overlay.hidden) pollJob();
      }
    });
    async function renderJob(job) {
      state.jobState = job.state;
      element("job-area").hidden = false;
      const total = Number(job.total) || 0;
      const completed = Number(job.completed) || 0;
      element("progress").max = Math.max(1, total);
      element("progress").value = completed;
      element("progress-text").textContent = `${completed} / ${total} 台，成功 ${job.successful || 0} 台，失败 ${job.failed || 0} 台。`;
      tableRows(element("result-rows"), job.results || [], row => [
        row.ip, row.ssh_user, row.ok ? (job.state === "running" ? "待保存" : "成功") : "失败", row.message,
      ]);
      const terminal = job.state === "done" || job.state === "failed";
      showMessage(job.message || (terminal ? "导入任务已结束。" : "正在导入，请稍候…"), job.state === "failed" || Boolean(job.failed));
      if (terminal && job.backup) element("progress-text").textContent += " 原配置已自动备份。";
      updateControls();
      if (terminal && state.refreshedJob !== state.jobId) {
        state.refreshedJob = state.jobId;
        try {
          if (typeof window.reloadDevices === "function") await window.reloadDevices();
          if (typeof window.refreshMeta === "function") await window.refreshMeta();
          if (typeof window.renderAll === "function") window.renderAll();
        } catch (_) {
          showMessage("导入任务已结束，请刷新网页查看最新设备列表。", Boolean(job.failed));
        }
      }
    }
    async function pollJob() {
      if (state.polling || overlay.hidden || !isRunning()) return;
      clearTimeout(state.timer);
      state.polling = true;
      try {
        const job = await request("/api/import/jobs/" + encodeURIComponent(state.jobId));
        await renderJob(job);
      } catch (error) {
        showMessage(error.message + " 将自动重试获取进度。", true);
      } finally {
        state.polling = false;
        if (!overlay.hidden && isRunning()) state.timer = setTimeout(pollJob, 1000);
      }
    }
    launch.addEventListener("click", open);
    element("close").addEventListener("click", close);
    overlay.addEventListener("click", event => { if (event.target === overlay) close(); });
    for (const input of form.querySelectorAll("input")) {
      input.addEventListener(input.type === "file" || input.type === "checkbox" ? "change" : "input", invalidate);
    }
    // Capture Escape so the dashboard does not also close the underlying dialog.
    document.addEventListener("keydown", event => {
      if (overlay.hidden) return;
      if (event.key === "Escape") {
        event.preventDefault();
        event.stopImmediatePropagation();
        close();
      } else if (event.key === "Tab") {
        const controls = [...overlay.querySelectorAll("button, input, summary")].filter(node => !node.disabled && node.getClientRects().length);
        const first = controls[0];
        const last = controls[controls.length - 1];
        if (event.shiftKey && document.activeElement === first) { event.preventDefault(); last.focus(); }
        else if (!event.shiftKey && document.activeElement === last) { event.preventDefault(); first.focus(); }
      }
    }, true);
    updateControls();
  }
  if (document.readyState === "loading") document.addEventListener("DOMContentLoaded", initialize, {once: true});
  else initialize();
})();
