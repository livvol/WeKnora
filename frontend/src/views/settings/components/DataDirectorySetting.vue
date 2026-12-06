<template>
  <div v-if="supported" class="setting-row">
    <div class="setting-info">
      <label>{{ $t('settings.dataDirectory.title') }}</label>
      <p class="desc">{{ $t('settings.dataDirectory.description') }}</p>

      <dl class="paths">
        <dt>{{ $t('settings.dataDirectory.database') }}</dt>
        <dd><code>{{ activeDir }}</code></dd>
        <dt>{{ $t('settings.dataDirectory.files') }}</dt>
        <dd><code>{{ activeFilesDir }}</code></dd>
        <template v-if="preference">
          <dt>{{ $t('settings.dataDirectory.newDirectory') }}</dt>
          <dd><code>{{ preference }}</code></dd>
          <dt>{{ $t('settings.dataDirectory.defaultLabel') }}</dt>
          <dd><code>{{ defaultDir }}</code></dd>
        </template>
      </dl>

      <p v-if="pendingRestart" class="hint">{{ $t('settings.dataDirectory.pendingRestart') }}</p>
      <p v-if="error" class="hint hint--error">
        {{ $t('settings.dataDirectory.errorPrefix') }}{{ error }}
      </p>

      <div v-if="legacyDirs.length" class="legacy">
        <p class="legacy-title">
          {{ $t('settings.dataDirectory.legacyTitle') }}
          <span class="legacy-size">{{ legacySize }}</span>
        </p>
        <p class="desc">{{ $t('settings.dataDirectory.legacyDescription') }}</p>
        <code v-for="dir in legacyDirs" :key="dir" class="legacy-path">{{ dir }}</code>
        <p v-if="!canClean" class="hint">{{ $t('settings.dataDirectory.removableNote') }}</p>
        <t-button
          v-if="canClean"
          class="legacy-clean"
          theme="danger"
          variant="outline"
          size="small"
          :loading="cleaning"
          @click="onCleanLegacy"
        >
          {{ $t('settings.dataDirectory.clean') }}
        </t-button>
      </div>
    </div>
    <div class="setting-control">
      <t-button theme="default" variant="outline" :loading="picking" @click="onChangeDirectory">
        {{ $t('settings.dataDirectory.change') }}
      </t-button>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, h, onMounted, ref } from 'vue'
import { DialogPlugin, MessagePlugin } from 'tdesign-vue-next'
import { useI18n } from 'vue-i18n'

const { t } = useI18n()

const supported = ref(false)
const preference = ref('')
const activeDir = ref('')
const activeFilesDir = ref('')
const defaultDir = ref('')
const pendingRestart = ref(false)
const error = ref('')
const legacyDirs = ref<string[]>([])
const legacyBytes = ref(0)
const canClean = ref(false)
const picking = ref(false)
const cleaning = ref(false)

const nativeApp = () => (window as any).go?.main?.App
const legacySize = computed(() => formatBytes(legacyBytes.value))

onMounted(refresh)

async function refresh() {
  const app = nativeApp()
  if (!app?.GetDesktopDataDirSupported) return
  try {
    supported.value = await Promise.resolve(app.GetDesktopDataDirSupported())
    if (!supported.value) return
    preference.value = await Promise.resolve(app.GetDesktopDataDir())
    activeDir.value = await Promise.resolve(app.GetDesktopDataDirActive())
    activeFilesDir.value = await Promise.resolve(app.GetDesktopDataDirActiveFiles())
    defaultDir.value = await Promise.resolve(app.GetDesktopDataDirDefault())
    pendingRestart.value = await Promise.resolve(app.GetDesktopDataDirPendingRestart())
    error.value = await Promise.resolve(app.GetDesktopDataDirError())
    legacyDirs.value = (await Promise.resolve(app.GetDesktopLegacyDataDirs())) || []
    legacyBytes.value = await Promise.resolve(app.GetDesktopLegacyDataBytes())
    canClean.value = await Promise.resolve(app.CanCleanDesktopLegacyData())
  } catch {
    supported.value = false
  }
}

async function onChangeDirectory() {
  const app = nativeApp()
  if (!app?.PickDesktopDataDir) return
  picking.value = true
  try {
    const dir = await Promise.resolve(app.PickDesktopDataDir())
    if (!dir) return
    const dialog = DialogPlugin.confirm({
      header: t('settings.dataDirectory.changeConfirmTitle'),
      body: () => pathNotice(t('settings.dataDirectory.changeConfirmBody'), dir),
      confirmBtn: { content: t('settings.dataDirectory.changeConfirmOk') },
      cancelBtn: { content: t('settings.dataDirectory.changeConfirmCancel') },
      onConfirm: async () => {
        try {
          await Promise.resolve(app.SetDesktopDataDir(dir))
          MessagePlugin.success(t('settings.dataDirectory.saved'))
          await refresh()
        } catch (err) {
          MessagePlugin.error(describeFailure(t('settings.dataDirectory.saveFailed'), err))
        } finally {
          dialog.destroy()
        }
      },
      onClose: () => dialog.destroy(),
    })
  } finally {
    picking.value = false
  }
}

async function onCleanLegacy() {
  const app = nativeApp()
  if (!app?.CleanDesktopLegacyData) return
  const dialog = DialogPlugin.confirm({
    header: t('settings.dataDirectory.cleanConfirmTitle'),
    body: () => pathNotice(t('settings.dataDirectory.cleanConfirmBody'), legacyDirs.value),
    theme: 'danger',
    confirmBtn: { content: t('settings.dataDirectory.cleanConfirmOk'), theme: 'danger' },
    cancelBtn: { content: t('settings.dataDirectory.cleanConfirmCancel') },
    onConfirm: async () => {
      cleaning.value = true
      try {
        await Promise.resolve(app.CleanDesktopLegacyData())
        MessagePlugin.success(t('settings.dataDirectory.cleaned'))
        await refresh()
      } catch (err) {
        MessagePlugin.error(describeFailure(t('settings.dataDirectory.cleanFailed'), err))
      } finally {
        cleaning.value = false
        dialog.destroy()
      }
    },
    onClose: () => dialog.destroy(),
  })
}

// Paths get their own lines: a long directory name must stay readable and must
// not be wrapped into something the user could mistake for two paths.
function pathNotice(text: string, paths: string | string[]) {
  const list = Array.isArray(paths) ? paths : [paths]
  return h('div', { style: 'display: flex; flex-direction: column; gap: 8px;' }, [
    h('span', text),
    ...list.map((dir) =>
      h('code', { style: 'word-break: break-all;' }, dir)
    ),
  ])
}

function describeFailure(prefix: string, err: unknown): string {
  const detail = err instanceof Error ? err.message : String(err ?? '')
  return detail ? `${prefix}: ${detail}` : prefix
}

function formatBytes(bytes: number): string {
  if (!bytes) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB', 'TB']
  let value = bytes
  let unit = 0
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024
    unit += 1
  }
  return `${unit === 0 ? value : value.toFixed(1)} ${units[unit]}`
}
</script>

<style scoped lang="less">
@import (reference) '@/components/css/settings-section.less';

.setting-row {
  .setting-row();
}

.setting-info {
  .setting-info();

  max-width: 70%;
}

.setting-control {
  .setting-control();
}

.paths {
  display: grid;
  grid-template-columns: auto 1fr;
  gap: 4px 12px;
  margin: 12px 0 0;

  dt {
    color: var(--td-text-color-secondary);
    font-size: var(--app-text-md);
    line-height: 1.6;
  }

  dd {
    margin: 0;
    min-width: 0;
  }

  code {
    display: inline-block;
    padding: 1px 6px;
    border-radius: var(--app-radius-sm);
    background: var(--td-bg-color-secondarycontainer);
    color: var(--td-text-color-primary);
    font-size: var(--app-text-sm);
    word-break: break-all;
  }
}

.hint {
  margin: 10px 0 0;
  color: var(--td-text-color-secondary);
  font-size: var(--app-text-sm);
  line-height: 1.5;

  &--error {
    color: var(--td-error-color);
  }
}

.legacy {
  margin-top: 16px;
  padding: 12px;
  border-radius: var(--app-radius-md);
  background: var(--td-bg-color-secondarycontainer);

  .legacy-title {
    display: flex;
    align-items: center;
    gap: 8px;
    margin: 0 0 4px;
    color: var(--td-text-color-primary);
    font-size: var(--app-text-md);
    font-weight: 500;
  }

  .legacy-size {
    color: var(--td-text-color-secondary);
    font-weight: 400;
  }

  .legacy-path {
    display: block;
    margin-top: 6px;
    color: var(--td-text-color-primary);
    font-size: var(--app-text-sm);
    word-break: break-all;
  }

  .legacy-clean {
    margin-top: 10px;
  }
}
</style>
