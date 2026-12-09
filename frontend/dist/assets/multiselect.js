function recognizedRegionCode(iataCode) {
  const code = (iataCode || '').trim();
  return /^[A-Za-z]{3}$/.test(code) ? code.toUpperCase() : '';
}

function buildRegionOptions(results) {
  const regions = new Map();
  for (const result of results) {
    const code = recognizedRegionCode(result.iataCode);
    if (!code) continue;
    if (!regions.has(code)) regions.set(code, { name: result.chineseName || code, count: 0 });
    regions.get(code).count++;
  }
  return [...regions].sort(([a], [b]) => a.localeCompare(b))
    .map(([code, { name, count }]) => ({ code, count, display: `${code} (${name}) · ${count} 项` }));
}

export function createCheckMenu({ ref, watch, createVNode: h }) {
  return {
    props: {
      label: { type: String, required: true },
      options: { type: Array, required: true },
      modelValue: { type: Array, required: true },
      disabled: Boolean,
    },
    emits: ['update:modelValue'],
    setup(props, { emit }) {
      const open = ref(false);
      const root = ref(null);
      const trigger = ref(null);
      watch(() => props.disabled, disabled => {
        if (disabled) open.value = false;
      });
      watch(open, (isOpen, _, onCleanup) => {
        if (!isOpen) return;
        const closeOutside = event => {
          if (!root.value?.contains(event.target)) open.value = false;
        };
        document.addEventListener('pointerdown', closeOutside, true);
        onCleanup(() => document.removeEventListener('pointerdown', closeOutside, true));
      });

      function closeOnBlur(event) {
        if (event.relatedTarget && !event.currentTarget.contains(event.relatedTarget)) open.value = false;
      }

      function closeOnEscape(event) {
        if (event.key === 'Escape' && open.value) {
          event.stopPropagation();
          open.value = false;
          trigger.value.focus();
        }
      }

      function checkRow(key, label, checked, onChange) {
        return h('label', { key, class: 'cfs-check-row' }, [
          h('input', { type: 'checkbox', checked, onChange }),
          h('span', null, label),
        ]);
      }

      return () => {
        const selected = new Set(props.modelValue);
        const allChecked = selected.size > 0 && selected.size === props.options.length;
        let summary = props.label;
        if (selected.size === 1) summary = String(props.modelValue[0]);
        if (selected.size > 1) summary = allChecked ? '全部' : `${selected.size} 项`;

        return h('div', {
          ref: root,
          class: 'cfs-check-menu',
          onFocusout: closeOnBlur,
          onKeydown: closeOnEscape,
        }, [
          h('button', {
            ref: trigger,
            type: 'button',
            class: 'cfs-check-trigger',
            disabled: props.disabled,
            'aria-label': `${props.label}，${selected.size ? `已选 ${selected.size} 项` : '未选择'}`,
            'aria-expanded': open.value,
            onClick: () => { open.value = !open.value; },
          }, summary),
          open.value ? h('div', { class: 'cfs-check-options', role: 'group', 'aria-label': props.label }, [
            checkRow('all', '全选', allChecked, () => {
              emit('update:modelValue', allChecked ? [] : props.options.map(option => option.code));
            }),
            ...props.options.map(({ code, display }) => checkRow(code, display, selected.has(code), event => {
              if (event.target.checked) selected.add(code);
              else selected.delete(code);
              emit('update:modelValue', props.options.map(option => option.code).filter(value => selected.has(value)));
            })),
          ]) : null,
        ]);
      };
    },
  };
}

export function createRegionChecklist({ createVNode: h }) {
  return {
    props: {
      label: { type: String, required: true },
      options: { type: Array, required: true },
      modelValue: { type: Array, required: true },
      disabled: Boolean,
    },
    emits: ['update:modelValue'],
    setup(props, { emit }) {
      function checkbox(key, text, checked, onChange, indeterminate = false) {
        return h('label', { key, class: 'cfs-inline-region' }, [
          h('input', { type: 'checkbox', checked, indeterminate, disabled: props.disabled, onChange }),
          h('span', null, text),
        ]);
      }

      return () => {
        if (!props.options.length) return null;
        const checked = new Set(props.modelValue);
        const codes = props.options.map(option => option.code);
        const all = codes.every(code => checked.has(code));
        return h('div', { class: 'cfs-region-checklist', role: 'group', 'aria-label': props.label }, [
          checkbox('all', '全选', all, () => emit('update:modelValue', all ? [] : codes), !all && checked.size > 0),
          ...props.options.map(({ code, display }) => checkbox(code, display, checked.has(code), event => {
            if (event.target.checked) checked.add(code);
            else checked.delete(code);
            emit('update:modelValue', codes.filter(value => checked.has(value)));
          })),
        ]);
      };
    },
  };
}

const exportCountPresets = [100, 200, 500, 1000];

export function createExportDialog({ ref, watch, createVNode: h }, RegionChecklist) {
  return {
    props: { visible: Boolean, regions: { type: Array, required: true }, preview: { type: Function, required: true } },
    emits: ['close', 'confirm'],
    setup(props, { emit }) {
      const dialog = ref(null);
      const format = ref('csv');
      const layout = ref('default');
      const selectedRegions = ref([]);
      const exportCount = ref('');
      const includeAttribution = ref(false);
      const previewText = ref('');
      const previewStatus = ref('');
      const previewLoading = ref(false);
      let manualCount = null;
      let previewRequest = 0;

      function availableCount(regions) {
        const selected = new Set(regions);
        return props.regions.reduce((count, region) => count + (selected.has(region.code) ? region.count : 0), 0);
      }

      function changeRegions(regions) {
        selectedRegions.value = regions;
        const available = availableCount(regions);
        exportCount.value = available ? Math.min(manualCount ?? available, available) : '';
      }

      function setExportCount(value, available) {
        exportCount.value = value;
        const count = Number(value);
        if (Number.isInteger(count) && count >= 1 && count <= available) {
          manualCount = count === available ? null : count;
        }
      }

      watch(() => props.visible, visible => {
        if (visible) {
          format.value = 'csv';
          layout.value = 'default';
          includeAttribution.value = false;
          manualCount = null;
          changeRegions(props.regions.map(region => region.code));
          dialog.value.showModal();
        } else if (dialog.value.open) {
          dialog.value.close();
        }
      });

      watch([() => props.visible, format, layout, selectedRegions, exportCount, includeAttribution], () => {
        previewRequest++;
        previewText.value = '';
        previewStatus.value = '';
        previewLoading.value = false;
      });

      async function loadPreview(count) {
        const request = ++previewRequest;
        previewLoading.value = true;
        previewStatus.value = '';
        try {
          const text = await props.preview(format.value, layout.value, selectedRegions.value, count, includeAttribution.value);
          if (request === previewRequest) previewText.value = text;
        } catch (error) {
          if (request === previewRequest) previewStatus.value = `预览失败：${error?.message || String(error)}`;
        } finally {
          if (request === previewRequest) previewLoading.value = false;
        }
      }

      async function copyPreview() {
        const request = previewRequest;
        try {
          const copied = await window.runtime.ClipboardSetText(previewText.value);
          if (request === previewRequest) previewStatus.value = copied ? '已复制到剪贴板' : '复制失败，请重试';
        } catch {
          if (request === previewRequest) previewStatus.value = '复制失败，请重试';
        }
      }

      function option(name, value, label, selection) {
        return h('label', { class: 'cfs-export-option' }, [
          h('input', { type: 'radio', name, value, checked: selection.value === value,
            onChange: () => { selection.value = value; } }),
          h('span', null, label),
        ]);
      }

      return () => {
        const available = availableCount(selectedRegions.value);
        const count = Number(exportCount.value);
        const validCount = Number.isInteger(count) && count >= 1 && count <= available;
        return h('dialog', {
          ref: dialog, class: 'cfs-export-dialog', 'aria-labelledby': 'cfs-export-title',
          onCancel: event => { event.preventDefault(); emit('close'); },
        }, [h('form', {
          onSubmit: event => {
            event.preventDefault();
            if (validCount) emit('confirm', format.value, layout.value, selectedRegions.value, count, includeAttribution.value);
          },
        }, [
          h('h2', { id: 'cfs-export-title' }, '导出结果'),
          h('div', { class: 'cfs-export-row', role: 'group', 'aria-label': '文件格式' }, [
            h('span', null, '格式'),
            option('cfs-export-format', 'csv', 'CSV', format),
            option('cfs-export-format', 'txt', 'TXT', format),
          ]),
          h('div', { class: 'cfs-export-row', role: 'group', 'aria-label': '内容样式' }, [
            h('span', null, '样式'),
            option('cfs-export-layout', 'default', '默认', layout),
            option('cfs-export-layout', 'compact', '精简', layout),
          ]),
          h('div', { class: 'cfs-export-regions' }, [
            h('span', null, '地区'),
            h(RegionChecklist, {
              label: '导出地区', options: props.regions, modelValue: selectedRegions.value,
              'onUpdate:modelValue': changeRegions,
            }),
          ]),
          h('div', { class: 'cfs-export-count' }, [
            h('label', { for: 'cfs-export-count' }, '导出数量'),
            h('input', {
              id: 'cfs-export-count', type: 'number', min: 1, max: available, step: 1, value: exportCount.value,
              disabled: !available, 'aria-describedby': 'cfs-export-available',
              onInput: event => setExportCount(event.target.value, available),
            }),
            h('div', { class: 'cfs-export-presets', role: 'group', 'aria-label': '导出数量预设' },
              exportCountPresets.map(preset => h('button', {
                key: preset, type: 'button', disabled: preset > available, 'aria-pressed': preset === count,
                onClick: () => setExportCount(preset, available),
              }, String(preset)))),
            h('span', { id: 'cfs-export-available', 'aria-live': 'polite' }, `可导出 ${available} 条`),
          ]),
          h('label', { class: 'cfs-export-attribution' }, [
            h('input', { type: 'checkbox', checked: includeAttribution.value,
              onChange: event => { includeAttribution.value = event.target.checked; } }),
            h('span', null, '包含机房 / 商家'),
          ]),
          previewText.value ? h('div', { class: 'cfs-export-preview' }, [
            h('label', { for: 'cfs-export-preview-text' }, '导出预览'),
            h('textarea', { id: 'cfs-export-preview-text', rows: 6, wrap: 'off', readonly: true,
              value: previewText.value }),
            h('div', { class: 'cfs-export-actions' }, [
              h('button', { type: 'button', onClick: copyPreview }, '一键复制'),
            ]),
          ]) : null,
          previewStatus.value ? h('div', { role: 'status' }, previewStatus.value) : null,
          h('div', { class: 'cfs-export-actions' }, [
            h('button', { type: 'button', onClick: () => emit('close') }, '取消'),
            h('button', { type: 'button', disabled: !validCount || previewLoading.value,
              onClick: () => loadPreview(count) }, previewLoading.value ? '正在生成…' : '预览导出'),
            h('button', { type: 'submit', class: 'cfs-export-submit', disabled: !validCount }, '导出'),
          ]),
        ])]);
      };
    },
  };
}

function requestCountryLatencyLimits(results, regions) {
  const selectedRegions = new Set(regions);
  const countries = new Map();
  let total = 0;
  for (const result of results) {
    if (selectedRegions.size && !selectedRegions.has((result.iataCode || '').trim().toUpperCase())) continue;
    const code = (result.countryCode || '').trim().toUpperCase();
    if (!countries.has(code)) countries.set(code, []);
    countries.get(code).push(result.latencyMs);
    total++;
  }

  const dialog = document.createElement('dialog');
  dialog.className = 'cfs-export-dialog cfs-country-latency-dialog';
  dialog.setAttribute('aria-labelledby', 'cfs-country-latency-title');
  dialog.setAttribute('aria-describedby', 'cfs-country-latency-note');
  dialog.innerHTML = `<form>
    <h2 id="cfs-country-latency-title">国家延迟上限</h2>
    <p id="cfs-country-latency-note">默认上限是本轮各国家或地区候选线路的平均扫描延迟，可手动调整。</p>
    <div class="cfs-country-latency-list"></div>
    <p class="cfs-country-latency-count" aria-live="polite"></p>
    <p class="cfs-country-latency-batch-note"></p>
    <div class="cfs-export-actions">
      <button type="button">取消</button>
      <button type="submit" class="cfs-export-submit">开始测速</button>
    </div>
  </form>`;
  const form = dialog.querySelector('form');
  const list = dialog.querySelector('.cfs-country-latency-list');
  const summary = dialog.querySelector('.cfs-country-latency-count');
  dialog.querySelector('.cfs-country-latency-batch-note').textContent = regions.length
    ? '每轮最多测速 50 条。所选地区均分名额，各地区优先测低延迟线路，剩余名额分给其他地区。'
    : '为减少触发 Cloudflare 限流，每轮按延迟从低到高选取最多 50 条符合上限的线路测速。';
  const start = dialog.querySelector('[type="submit"]');
  const names = new Intl.DisplayNames(['zh-CN'], { type: 'region' });
  const inputs = [...countries].sort(([a], [b]) => Number(!a) - Number(!b) || a.localeCompare(b)).map(([code, latencies]) => {
    const country = /^[A-Z]{2}$/.test(code) ? `${names.of(code)}（${code}）` : code || '国家或地区未知';
    const row = document.createElement('label');
    const name = document.createElement('span');
    name.textContent = country;
    const input = document.createElement('input');
    input.type = 'number';
    input.step = 'any';
    input.required = true;
    const average = latencies.reduce((sum, latency) => sum + latency, 0) / latencies.length;
    input.value = String(Number(average.toFixed(3)));
    const unit = document.createElement('span');
    unit.textContent = 'ms';
    row.append(name, input, unit);
    list.append(row);
    return { code, input, latencies };
  });

  function updateCount() {
    let eligible = 0;
    let valid = true;
    for (const { input, latencies } of inputs) {
      const limit = input.valueAsNumber;
      if (!Number.isFinite(limit) || limit <= 0) {
        valid = false;
        continue;
      }
      for (const latency of latencies) if (latency <= limit) eligible++;
    }
    summary.textContent = `总条数 ${total} 条，${valid ? `符合上限 ${eligible} 条` : '请输入大于 0 的延迟上限。'}`;
    start.disabled = !valid || eligible === 0;
  }

  return new Promise(resolve => {
    let limits = null;
    form.addEventListener('input', updateCount);
    form.addEventListener('submit', event => {
      event.preventDefault();
      if (start.disabled) return;
      limits = Object.fromEntries(inputs.map(({ code, input }) => [code, input.valueAsNumber]));
      dialog.close();
    });
    dialog.querySelector('[type="button"]').addEventListener('click', () => dialog.close());
    dialog.addEventListener('close', () => {
      dialog.remove();
      resolve(limits);
    }, { once: true });
    updateCount();
    document.body.append(dialog);
    dialog.showModal();
  });
}

export function createScanActions({ refs, settings, app, on, off, showDialog, appendLog, clearLogs, nextTick }) {
  const {
    busy, scanRunning, scanResults, speedResults, rejectedSpeedResults, speedTestCompleted, activeTab, selectedRegions, selectedPorts,
    regionOptions, progressPercent, statusText, speedText, checkingRoute, routeState, routeRefreshing,
    exportVisible, exporting, exportRegionOptions,
  } = refs;
  let task = null;

  function changeRegionSelection(regions) {
    selectedRegions.value = regions;
  }

  function updateScanResults(results) {
    scanResults.value = results;
    regionOptions.value = buildRegionOptions(results);
    if (selectedRegions.value.length) {
      const available = new Set(regionOptions.value.map(option => option.code));
      changeRegionSelection(selectedRegions.value.filter(code => available.has(code)));
    }
  }

  function begin(kind, status, counters, handlers) {
    const events = { 'log-message': appendLog, ...handlers };
    const current = { kind, stopping: false, events: Object.keys(events) };
    task = current;
    busy.value = true;
    scanRunning.value = kind === 'scan';
    progressPercent.value = 0;
    statusText.value = status;
    speedText.value = counters;
    for (const [event, handler] of Object.entries(events)) {
      off(event);
      on(event, (...args) => { if (task === current) handler(...args); });
    }
    return current;
  }

  function finish(current, status) {
    if (task !== current) return;
    for (const event of current.events) off(event);
    task = null;
    busy.value = false;
    scanRunning.value = false;
    statusText.value = current.stopping ? '任务已停止' : status;
  }

  function fail(current, error) {
    if (task !== current) return;
    const message = error?.message || String(error);
    appendLog(message);
    finish(current, '就绪');
    showDialog(message, 'alert');
  }

  function describeRoutes(routes) {
    return routes.map(({ version, state, device }) => {
      const label = version ? `IPv${version}` : '出站路径';
      const status = state === 'direct' ? '直连网卡' :
        state === 'tunnel' ? '检测到 TUN/VPN 隧道' : '无法确认是否直连';
      return `${label}：${status}${device ? `（${device}）` : ''}`;
    }).join('\n');
  }

  async function readRoutes(check) {
    try {
      const routes = await check();
      if (Array.isArray(routes) && routes.length) return routes;
    } catch {
      // A failed route query cannot establish direct access.
    }
    return [{ state: 'unknown' }];
  }

  async function refreshRouteStatus() {
    if (routeRefreshing.value) return;
    routeRefreshing.value = true;
    try {
      const routes = await readRoutes(() => app().CheckDirectRoute(0));
      if (routes.some(route => route.state === 'tunnel')) routeState.value = 'tunnel';
      else if (routes.some(route => route.state === 'direct')) routeState.value = 'direct';
      else routeState.value = 'unknown';
    } finally {
      routeRefreshing.value = false;
    }
  }

  async function runWithRoute(check, start) {
    if (busy.value || checkingRoute.value) return;
    checkingRoute.value = true;
    void refreshRouteStatus();
    const routes = await readRoutes(check);
    checkingRoute.value = false;
    if (routes.some(route => route.state === 'tunnel')) {
      showDialog(`${describeRoutes(routes)}\n请关闭 TUN/VPN 或切换为直连后重试。`, 'alert');
      return;
    }
    if (routes.some(route => route.state !== 'direct')) {
      showDialog(`${describeRoutes(routes)}\n仍要继续本次任务吗？`, 'confirm', start);
      return;
    }
    await start();
  }

  async function startScan(version) {
    if (busy.value || checkingRoute.value) return;
    const ports = [...selectedPorts.value];
    if (!ports.length) {
      showDialog('请至少勾选一个端口', 'alert');
      return;
    }
    await runWithRoute(() => app().CheckDirectRoute(version), () => runScan(version, ports));
  }

  async function runScan(version, ports) {
    if (busy.value) return;
    const previousScan = scanResults.value;
    const previousSpeed = speedResults.value;
    const previousRejected = rejectedSpeedResults.value;
    const previousOptions = regionOptions.value;
    const previouslyMeasured = speedTestCompleted.value;
    clearLogs();
    speedResults.value = [];
    rejectedSpeedResults.value = [];
    speedTestCompleted.value = false;
    scanResults.value = [];
    regionOptions.value = [];
    activeTab.value = 'log';
    let pendingResults = [];
    let batchTimer = null;
    function clearBatch() {
      clearTimeout(batchTimer);
      batchTimer = null;
      pendingResults = [];
    }
    const current = begin('scan', `IPv${version}扫描中...`, '速度: 0 项/秒', {
      'scan-result': result => {
        pendingResults.push(result);
        if (batchTimer !== null) return;
        batchTimer = setTimeout(() => {
          if (task === current) {
            for (const pending of pendingResults) scanResults.value.push(pending);
          }
          clearBatch();
        }, 80);
      },
      'scan-progress': (done, total, found, rate) => {
        if (total > 0) progressPercent.value = done / total * 100;
        if (!current.stopping) statusText.value = `扫描中: ${done}/${total} (${found} 项可用)`;
        speedText.value = `速度: ${rate.toFixed(1)} 项/秒`;
      },
      'scan-completed': returned => {
        clearBatch();
        const results = returned || [];
        updateScanResults(results);
        const portCounts = new Map(ports.map(port => [port, 0]));
        for (const result of results) {
          portCounts.set(result.port, (portCounts.get(result.port) || 0) + 1);
        }
        appendLog(`可用地址与端口组合共 ${results.length} 项，识别到 ${regionOptions.value.length} 个地区。`);
        for (const [port, count] of portCounts) appendLog(`端口 ${port}：${count} 项`);
        speedText.value = '速度: 0 项/秒';
        finish(current, '扫描完成');
      },
    });
    try {
      await app().StartMultiPortScan(version, ports, settings.maxWorkers, settings.latencyThreshold,
        settings.v4Sample, settings.v6Sample);
    } catch (error) {
      clearBatch();
      if (task === current) {
        scanResults.value = previousScan;
        speedResults.value = previousSpeed;
        rejectedSpeedResults.value = previousRejected;
        speedTestCompleted.value = previouslyMeasured;
        regionOptions.value = previousOptions;
      }
      fail(current, error);
    }
  }

  async function startSpeedTest(regional) {
    if (busy.value || checkingRoute.value || !scanResults.value.length) return;
    const regions = regional ? [...selectedRegions.value] : [];
    if (regional && !regions.length) {
      showDialog('请至少勾选一个地区', 'alert');
      return;
    }
    const countryLimits = await requestCountryLatencyLimits(scanResults.value, regions);
    if (!countryLimits) return;
    const minimumSpeed = settings.minimumSpeedMBps;
    await runWithRoute(() => app().CheckCountrySpeedTestRoute(regions, countryLimits),
      () => runSpeedTest(regional, regions, minimumSpeed, countryLimits));
  }

  async function runSpeedTest(regional, regions, minimumSpeed, countryLimits) {
    if (busy.value) return;
    const previousSpeed = speedResults.value;
    const previousRejected = rejectedSpeedResults.value;
    const previousTab = activeTab.value;
    speedResults.value = [];
    rejectedSpeedResults.value = [];
    activeTab.value = 'speed';
    let waitTimer = null;
    function clearWaitTimer() {
      clearInterval(waitTimer);
      waitTimer = null;
    }
    const current = begin('speed', regional ? '地区测速中...' : '完全测速中...', '测速进度: 0/0', {
      'speed-result': result => {
        speedResults.value.push(result);
      },
      'speed-rejected': result => {
        rejectedSpeedResults.value.push({ ...result, rejected: true });
      },
      'speed-progress': (done, total) => {
        clearWaitTimer();
        if (total > 0) progressPercent.value = done / total * 100;
        if (!current.stopping) statusText.value = `测速中: ${done}/${total}`;
        speedText.value = `测速进度: ${done}/${total}`;
      },
      'speed-rate-limit': retryAt => {
        clearWaitTimer();
        const resumeTime = new Date(retryAt).toLocaleString('zh-CN', { hour12: false });
        function updateCountdown() {
          if (current.stopping) {
            clearWaitTimer();
            return;
          }
          const seconds = Math.ceil((retryAt - Date.now()) / 1000);
          if (seconds <= 0) {
            statusText.value = '正在续测当前条目…';
            clearWaitTimer();
            return;
          }
          statusText.value = `HTTP 429 暂停测速，预计 ${resumeTime} 续测`;
        }
        waitTimer = setInterval(updateCountdown, 1000);
        updateCountdown();
      },
      'speed-completed': (returned, remainingCandidates) => {
        clearWaitTimer();
        speedResults.value = returned || [];
        speedTestCompleted.value = true;
        updateScanResults(remainingCandidates || []);
        activeTab.value = 'speed';
        const summary = `测速${current.stopping ? '已停止' : '完成'}，合格 ${speedResults.value.length} 项`;
        appendLog(`${summary}。`);
        finish(current, summary);
      },
    });
    try {
      await app().StartCountryFilteredSpeedTest(regions, minimumSpeed, countryLimits);
    } catch (error) {
      clearWaitTimer();
      if (task === current) {
        speedResults.value = previousSpeed;
        rejectedSpeedResults.value = previousRejected;
        activeTab.value = previousTab;
      }
      fail(current, error);
    }
  }

  function openExport() {
    if (busy.value || checkingRoute.value || exporting.value) return;
    const results = speedTestCompleted.value ? speedResults.value : scanResults.value;
    exportRegionOptions.value = buildRegionOptions(results);
    if (!exportRegionOptions.value.length) {
      showDialog('没有识别到地区的结果可导出', 'alert');
      return;
    }
    exportVisible.value = true;
  }

  async function exportResults(format, layout, regions, count, includeAttribution) {
    if (!exportVisible.value || exporting.value || !regions.length) return;
    exportVisible.value = false;
    exporting.value = true;
    const kind = speedTestCompleted.value ? '测速' : '扫描';
    try {
      await nextTick();
      const path = await app().ExportLimitedRegionResultsWithAttribution(format, layout, regions, count, includeAttribution);
      if (path) {
        appendLog(`已导出 ${count} 条${kind}结果：${path}`);
        statusText.value = '结果已导出';
      }
    } catch (error) {
      showDialog(`导出失败：${error?.message || String(error)}`, 'alert');
    } finally {
      exporting.value = false;
    }
  }

  function showStopDialog() {
    const current = task;
    if (!current || current.stopping) return;
    showDialog('确定要停止当前任务吗？', 'confirm', async () => {
      if (task !== current) return;
      current.stopping = true;
      statusText.value = '正在停止任务...';
      try {
        if (current.kind === 'scan') await app().StopScan();
        else await app().StopSpeedTest();
      } catch (error) {
        if (task !== current) return;
        current.stopping = false;
        statusText.value = '任务执行中...';
        appendLog(String(error));
      }
    });
  }

  return {
    startScan, startFullSpeed: () => startSpeedTest(false), startRegionSpeed: () => startSpeedTest(true), showStopDialog,
    refreshRouteStatus,
    changeRegionSelection, openExport, exportResults,
    closeExport: () => { exportVisible.value = false; },
  };
}
