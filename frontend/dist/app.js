(() => {
  const RING_RADIUS = 78;
  const RING_CIRCUMFERENCE = 2 * Math.PI * RING_RADIUS;
  const COOLDOWN_SECONDS = 3;

  const MODE_DESCRIPTIONS = {
    deep: '修剪进程工作集 + 清空 Standby 与系统文件缓存',
    light: '仅修剪进程工作集（温和释放，页面移入 Standby 缓存）',
  };

  let currentMode = 'deep';
  let isCleaning = false;
  let cooldownTimer = null;

  const els = {
    adminBadge: document.getElementById('adminBadge'),
    adminText: document.getElementById('adminText'),
    pinBtn: document.getElementById('pinBtn'),
    minBtn: document.getElementById('minBtn'),
    closeBtn: document.getElementById('closeBtn'),
    usedValue: document.getElementById('usedValue'),
    availValue: document.getElementById('availValue'),
    cachedValue: document.getElementById('cachedValue'),
    cacheTag: document.getElementById('cacheTag'),
    totalValue: document.getElementById('totalValue'),
    gaugeWrap: document.getElementById('gaugeWrap'),
    gaugeProgress: document.getElementById('gaugeProgress'),
    percentValue: document.getElementById('percentValue'),
    gaugeRatio: document.getElementById('gaugeRatio'),
    segmented: document.querySelector('.segmented'),
    modeDeepBtn: document.getElementById('modeDeepBtn'),
    modeLightBtn: document.getElementById('modeLightBtn'),
    modeDesc: document.getElementById('modeDesc'),
    purgeBtn: document.getElementById('purgeBtn'),
    purgeIcon: document.getElementById('purgeIcon'),
    spinIcon: document.getElementById('spinIcon'),
    purgeBtnText: document.getElementById('purgeBtnText'),
    cooldownBar: document.getElementById('cooldownBar'),
    resultCard: document.getElementById('resultCard'),
    resultEmpty: document.getElementById('resultEmpty'),
    resultBody: document.getElementById('resultBody'),
    resultModeTag: document.getElementById('resultModeTag'),
    resultHeroText: document.getElementById('resultHeroText'),
    resultMeta: document.getElementById('resultMeta'),
    resTrimmed: document.getElementById('resTrimmed'),
    resCacheFreed: document.getElementById('resCacheFreed'),
    resProcs: document.getElementById('resProcs'),
    resultNote: document.getElementById('resultNote'),
  };

  els.gaugeProgress.style.strokeDasharray = `${RING_CIRCUMFERENCE}`;
  els.gaugeProgress.style.strokeDashoffset = `${RING_CIRCUMFERENCE}`;

  // Disable native browser context menu for desktop feel.
  document.addEventListener('contextmenu', (e) => e.preventDefault());

  function formatBytes(bytes, forceMB = false) {
    if (!bytes || bytes <= 0) return '0 MB';
    const mb = bytes / (1024 * 1024);
    const gb = bytes / (1024 * 1024 * 1024);
    if (!forceMB && gb >= 1) {
      return `${gb.toFixed(gb >= 10 ? 1 : 2)} GB`;
    }
    if (mb >= 10) {
      return `${Math.round(mb)} MB`;
    }
    if (mb >= 1) {
      return `${mb.toFixed(1)} MB`;
    }
    return `${Math.max(1, Math.round(bytes / 1024))} KB`;
  }

  function formatGBShort(bytes) {
    if (!bytes || bytes <= 0) return '0.0 GB';
    return `${(bytes / (1024 * 1024 * 1024)).toFixed(1)} GB`;
  }

  function renderMemory(info) {
    if (!info) return;

    els.usedValue.textContent = formatBytes(info.usedBytes);
    els.availValue.textContent = formatBytes(info.availableBytes);
    els.cachedValue.textContent = formatBytes(info.cachedBytes);
    els.totalValue.textContent = formatGBShort(info.totalBytes);
    els.cacheTag.textContent = info.cacheSource === 'standby' ? 'Standby' : 'Cache';

    const pct = Math.max(0, Math.min(100, Number(info.usedPercent) || 0));
    els.percentValue.textContent = pct.toFixed(1);
    els.gaugeRatio.textContent = `${formatGBShort(info.usedBytes)} / ${formatGBShort(info.totalBytes)}`;

    const offset = RING_CIRCUMFERENCE * (1 - pct / 100);
    els.gaugeProgress.style.strokeDashoffset = `${offset}`;

    els.gaugeWrap.classList.remove('level-normal', 'level-warn', 'level-high');
    if (pct >= 85) {
      els.gaugeWrap.classList.add('level-high');
    } else if (pct >= 65) {
      els.gaugeWrap.classList.add('level-warn');
    } else {
      els.gaugeWrap.classList.add('level-normal');
    }

    if (info.isAdmin) {
      els.adminBadge.classList.add('is-admin');
      els.adminBadge.classList.remove('no-admin');
      els.adminText.textContent = '管理员';
      els.adminBadge.title = '已获取管理员权限，支持完整深度清理';
    } else {
      els.adminBadge.classList.add('no-admin');
      els.adminBadge.classList.remove('is-admin');
      els.adminText.textContent = '普通权限';
      els.adminBadge.title = '未以管理员运行，系统进程与 Standby 缓存将受限';
    }
  }

  function setMode(mode) {
    if (isCleaning) return;
    currentMode = mode === 'light' ? 'light' : 'deep';
    const isLight = currentMode === 'light';

    els.segmented.classList.toggle('is-light', isLight);
    els.modeDeepBtn.classList.toggle('active', !isLight);
    els.modeLightBtn.classList.toggle('active', isLight);
    els.modeDeepBtn.setAttribute('aria-selected', String(!isLight));
    els.modeLightBtn.setAttribute('aria-selected', String(isLight));
    els.modeDesc.textContent = MODE_DESCRIPTIONS[currentMode];
  }

  function renderResult(res) {
    els.resultEmpty.classList.add('hidden');
    els.resultBody.classList.remove('hidden');
    els.resultCard.classList.remove('empty', 'flash');
    els.resultCard.classList.add('has-result');
    // Trigger CSS flash animation cleanly.
    void els.resultCard.offsetWidth;
    els.resultCard.classList.add('flash');

    const isLight = res.mode === 'light';
    els.resultModeTag.textContent = isLight ? '轻度修剪' : '深度净化';
    els.resultModeTag.classList.toggle('light', isLight);

    if (res.physicalFreedBytes >= 1024 * 1024) {
      els.resultHeroText.textContent = `物理释放 +${formatBytes(res.physicalFreedBytes)}`;
    } else if (res.workingSetTrimmedBytes > 0) {
      els.resultHeroText.textContent = `工作集修剪 ${formatBytes(res.workingSetTrimmedBytes)}`;
    } else {
      els.resultHeroText.textContent = '当前内存已较充裕';
    }

    els.resultMeta.textContent = `${res.durationMs} ms`;
    els.resTrimmed.textContent = formatBytes(res.workingSetTrimmedBytes);
    els.resCacheFreed.textContent = res.cacheFreedBytes > 0
      ? `-${formatBytes(res.cacheFreedBytes)}`
      : (isLight ? '保留缓存' : '0 MB');
    els.resProcs.textContent = `${res.processedProcesses} / 跳 ${res.skippedProcesses}`;

    const notes = [];
    if (isLight && res.physicalFreedBytes < 10 * 1024 * 1024 && res.workingSetTrimmedBytes > 0) {
      notes.push('轻度模式已将工作集转入 Standby 缓存；需释放缓存可切至深度净化');
    }
    if (Array.isArray(res.warnings) && res.warnings.length > 0) {
      notes.push(res.warnings[0]);
    }

    if (notes.length > 0) {
      els.resultNote.textContent = notes[0];
      els.resultNote.classList.remove('hidden');
    } else {
      els.resultNote.classList.add('hidden');
    }
  }

  function startCooldown() {
    if (cooldownTimer) {
      clearInterval(cooldownTimer);
      cooldownTimer = null;
    }

    let remaining = COOLDOWN_SECONDS;
    els.purgeBtn.disabled = true;
    els.purgeBtn.classList.remove('is-running');
    els.purgeBtn.classList.add('is-cooldown');
    els.purgeIcon.classList.remove('hidden');
    els.spinIcon.classList.add('hidden');
    els.purgeBtnText.textContent = `冷却中 (${remaining}s)`;

    els.cooldownBar.style.transition = 'none';
    els.cooldownBar.style.width = '100%';
    void els.cooldownBar.offsetWidth;
    els.cooldownBar.style.transition = `width ${COOLDOWN_SECONDS}s linear`;
    els.cooldownBar.style.width = '0%';

    cooldownTimer = setInterval(() => {
      remaining -= 1;
      if (remaining <= 0) {
        clearInterval(cooldownTimer);
        cooldownTimer = null;
        els.purgeBtn.disabled = false;
        els.purgeBtn.classList.remove('is-cooldown');
        els.purgeBtnText.textContent = '一键释放内存';
      } else {
        els.purgeBtnText.textContent = `冷却中 (${remaining}s)`;
      }
    }, 1000);
  }

  function getBackend() {
    return window.go && window.go.main && window.go.main.App;
  }

  async function handlePurge() {
    const app = getBackend();
    if (!app || isCleaning) return;

    isCleaning = true;
    els.purgeBtn.disabled = true;
    els.purgeBtn.classList.add('is-running');
    els.gaugeWrap.classList.add('purging');
    els.purgeIcon.classList.add('hidden');
    els.spinIcon.classList.remove('hidden');
    els.purgeBtnText.textContent = currentMode === 'deep' ? '正在深度净化...' : '正在修剪工作集...';

    try {
      const result = await app.ReleaseMemory(currentMode);
      if (result && result.after) {
        renderMemory(result.after);
      }
      if (result) {
        renderResult(result);
      }
    } catch (err) {
      els.resultEmpty.classList.add('hidden');
      els.resultBody.classList.remove('hidden');
      els.resultCard.classList.remove('empty');
      els.resultHeroText.textContent = '释放失败';
      els.resultNote.textContent = String(err || '未知错误');
      els.resultNote.classList.remove('hidden');
    } finally {
      isCleaning = false;
      els.gaugeWrap.classList.remove('purging');
      startCooldown();
    }
  }

  // Bind UI events
  els.modeDeepBtn.addEventListener('click', () => setMode('deep'));
  els.modeLightBtn.addEventListener('click', () => setMode('light'));
  els.purgeBtn.addEventListener('click', handlePurge);

  els.pinBtn.addEventListener('click', async () => {
    const app = getBackend();
    if (!app) return;
    const pinned = await app.ToggleAlwaysOnTop();
    els.pinBtn.classList.toggle('pinned', Boolean(pinned));
    els.pinBtn.title = pinned ? '取消窗口置顶' : '窗口置顶';
  });

  els.minBtn.addEventListener('click', () => {
    const app = getBackend();
    if (app) app.MinimizeWindow();
  });

  els.closeBtn.addEventListener('click', () => {
    const app = getBackend();
    if (app) app.CloseApp();
  });

  async function bootstrap() {
    const app = getBackend();
    if (app) {
      try {
        const info = await app.GetMemoryInfo();
        renderMemory(info);
      } catch (e) {
        console.error('Initial GetMemoryInfo error:', e);
      }
    }

    if (window.runtime && typeof window.runtime.EventsOn === 'function') {
      window.runtime.EventsOn('memory:update', (info) => {
        renderMemory(info);
      });
    } else if (app) {
      setInterval(async () => {
        try {
          const info = await app.GetMemoryInfo();
          renderMemory(info);
        } catch (_) {}
      }, 1000);
    }
  }

  window.addEventListener('DOMContentLoaded', bootstrap);
})();
