<script setup lang="ts">
import { computed, ref, useId } from 'vue'
import { useI18n } from 'vue-i18n'
import { AButton, AButtonRow, ASelect, ASwitch, useToast } from '@/shared/ui'
import { isApiError } from '@/shared/api/http'
import { CodeConflict } from '@/shared/api/generated/dto'
import * as perm from '@/shared/api/generated/commands'
import type { PermissionName } from '@/shared/api/generated/commands'
import type { Moderator } from '@/shared/api/contract'
import { useModeratorsStore } from '../store'
import { invitePresets, presetPermissions } from '../presets'

/**
 * Edits one moderator's role and permissions (M4-02). The role select and the toggles are one
 * state: the select shows the preset the toggles add up to, or Custom.
 */
const props = defineProps<{
  moderator: Moderator
  /**
   * Where the buttons go: the dialog's row that stays in sight while the permissions scroll
   * (PG-07). Without it they follow the permissions.
   */
  actions?: HTMLElement | null
}>()
const emit = defineEmits<{ saved: [moderator: Moderator]; cancel: [] }>()

/** Every permission, in the bit order of the domain (the order of the generated constants). */
const allPermissions: PermissionName[] = [
  perm.PermissionNamePlaceBids,
  perm.PermissionNameEditLots,
  perm.PermissionNameSplit,
  perm.PermissionNameDelete,
  perm.PermissionNameChangeAmounts,
  perm.PermissionNameReviewAI,
  perm.PermissionNameTimer,
  perm.PermissionNamePickWinner,
  perm.PermissionNameRefunds,
  perm.PermissionNameViewAmounts,
  perm.PermissionNameUndoOthers,
  perm.PermissionNameGroupLots,
  perm.PermissionNameEditSettings,
  perm.PermissionNameRollback,
]

const { t } = useI18n()
const toast = useToast()
const store = useModeratorsStore()

/** The saved row the editor compares with; replaced by the reloaded row after a conflict. */
const current = ref<Moderator>(props.moderator)
const selected = ref<Set<string>>(new Set(props.moderator.permissions))
const busy = ref(false)
const error = ref('')

function sameSet(a: ReadonlySet<string>, b: readonly string[]): boolean {
  return a.size === b.length && b.every((name) => a.has(name))
}

const changed = computed(() => !sameSet(selected.value, current.value.permissions))
/** The server refuses an empty set; Remove is the way to take every permission away. */
const none = computed(() => selected.value.size === 0)
const canSave = computed(() => changed.value && !none.value)
const noneHintId = useId()

/** The preset last picked (m4-design §3.2): the grant's own, then the select's. */
const basePreset = ref<string>(props.moderator.preset)

function namedPreset(value: string): (typeof invitePresets)[number] | undefined {
  return invitePresets.find((name) => name === value)
}

/**
 * The preset the select shows: the one whose set equals the toggles, else the preset last
 * picked (shown as "changed"), else Custom.
 */
const shownPreset = computed(
  () =>
    invitePresets.find((name) => sameSet(selected.value, presetPermissions[name])) ??
    namedPreset(basePreset.value) ??
    perm.PresetCustom,
)

/** The toggles differ from the shown preset's set: "Co-host (changed)". */
const presetChanged = computed(() => {
  const named = namedPreset(shownPreset.value)
  return named !== undefined && !sameSet(selected.value, presetPermissions[named])
})

const presetOptions = computed(() =>
  [...invitePresets, perm.PresetCustom].map((value) => ({
    value,
    label: t(`moderators.presets.${value}`),
  })),
)

function choosePreset(value: string | undefined) {
  if (value) basePreset.value = value
  const named = namedPreset(value ?? '')
  if (named) selected.value = new Set(presetPermissions[named])
}

function setPermission(name: string, on: boolean) {
  const next = new Set(selected.value)
  if (on) next.add(name)
  else next.delete(name)
  selected.value = next
}

/** Someone else changed the grant: reload, and start over from the fresh row. */
async function onConflict() {
  try {
    await store.load()
  } catch {
    error.value = t('moderators.editor.failed')
    return
  }
  const fresh = store.items.find((item) => item.id === current.value.id)
  if (!fresh) {
    toast.show({ message: t('moderators.editor.conflict'), tone: 'danger' })
    emit('cancel')
    return
  }
  current.value = fresh
  basePreset.value = fresh.preset
  selected.value = new Set(fresh.permissions)
  error.value = t('moderators.editor.conflict')
}

async function save() {
  if (busy.value || !canSave.value) return
  busy.value = true
  error.value = ''
  try {
    const permissions = allPermissions.filter((name) => selected.value.has(name))
    const updated = await store.update(
      current.value.id,
      current.value.version,
      shownPreset.value,
      permissions,
    )
    emit('saved', updated)
  } catch (err) {
    if (isApiError(err, CodeConflict)) {
      await onConflict()
    } else {
      error.value = t('moderators.editor.failed')
    }
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="permission-editor" data-test="permission-editor">
    <div class="permission-editor__preset">
      <ASelect
        :model-value="shownPreset"
        :label="t('moderators.editor.preset')"
        :options="presetOptions"
        :disabled="busy"
        data-test="editor-preset"
        @update:model-value="choosePreset"
      />
      <span
        v-if="presetChanged"
        class="a-text-small permission-editor__changed"
        data-test="editor-preset-changed"
        >{{ t('moderators.editor.changed') }}</span
      >
    </div>

    <div
      class="permission-editor__list"
      role="group"
      :aria-label="t('moderators.editor.permissions')"
    >
      <ASwitch
        v-for="name in allPermissions"
        :key="name"
        :label="t(`moderators.permissions.${name}`)"
        :model-value="selected.has(name)"
        :disabled="busy"
        @update:model-value="setPermission(name, $event)"
      />
    </div>

    <!-- Why Save is off or failed is said next to it. -->
    <Teleport :to="actions" :disabled="!actions">
      <div class="permission-editor__actions">
        <p
          v-if="none"
          :id="noneHintId"
          class="a-text-small permission-editor__hint"
          data-test="editor-none"
        >
          {{ t('moderators.editor.none') }}
        </p>
        <p v-if="error" class="permission-editor__error" role="alert">{{ error }}</p>
        <AButtonRow stack align="end">
          <AButton
            variant="ghost"
            :disabled="busy"
            data-test="editor-cancel"
            @click="emit('cancel')"
          >
            {{ t('moderators.cancel') }}
          </AButton>
          <AButton
            :loading="busy"
            :disabled="!canSave"
            :aria-describedby="none ? noneHintId : undefined"
            data-test="editor-save"
            @click="save"
          >
            {{ t('moderators.editor.save') }}
          </AButton>
        </AButtonRow>
      </div>
    </Teleport>
  </div>
</template>

<style scoped>
.permission-editor {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}

.permission-editor__actions {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.permission-editor__preset {
  display: flex;
  align-items: flex-end;
  gap: var(--space-3);
}

.permission-editor__preset > :first-child {
  flex: 1 1 auto;
  min-width: 0;
}

.permission-editor__changed {
  padding-bottom: var(--space-2);
  color: var(--color-warning);
}

.permission-editor__list {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.permission-editor__hint {
  color: var(--color-text-2);
}

.permission-editor__error {
  color: var(--color-danger);
}
</style>
