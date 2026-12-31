<script setup lang="ts">
/**
 * Asks before an undo from the log takes later changes back too (M4-05), or says what to do
 * instead when it cannot: roll back to before the action (too many changes; also suggested
 * when the auction keeps changing) or undo the rollback that already reverted it. With the
 * permissions for it, each comes with a button that opens that flow (M4-06).
 */
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { AButton, AButtonRow, AModal, ASpinner } from '@/shared/ui'
import { MaxUndoTargets } from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'
import type { LogEntry } from '@/shared/api/generated/dto'
import { actorName, describeEntry, type DescribeContext } from './describe'
import { suggestRollbackFrom, type UndoAsk } from './useLogUndo'

const props = defineProps<{
  ask: UndoAsk | null
  /** The dependents, oldest first; a number when its entry could not be loaded. */
  entries: (LogEntry | number)[]
  ctx: DescribeContext
  busy: boolean
  loading: boolean
  /** The viewer may roll back (Roll back and Undo others), so the hints offer it. */
  canRollback?: boolean
}>()
const open = defineModel<boolean>('open', { default: false })
const emit = defineEmits<{
  confirm: []
  close: []
  /** Preview a rollback to right after `toSeq` (before the action). */
  rollback: [toSeq: number]
  /** Undo the rollback at `seq` instead. */
  undoRollback: [seq: number]
}>()

const { t } = useI18n()
const fmt = useFormat()

const title = computed(() => {
  switch (props.ask?.kind) {
    case 'tooMany':
      return t('log.undo.tooManyTitle')
    case 'rolledBack':
      return t('log.undo.rolledBackTitle')
    default:
      return t('log.undo.dependentsTitle')
  }
})

/** The dependents, newest first like the log, each with who did it and what. */
const rows = computed(() =>
  props.entries
    .map((e) =>
      typeof e === 'number'
        ? { seq: e, actor: '', lines: [t('log.undo.missing', { seq: e })] }
        : { seq: e.seq, actor: actorName(e.actor, props.ctx), lines: describeEntry(e, props.ctx) },
    )
    .reverse(),
)

const dependents = computed(() => (props.ask?.kind === 'dependents' ? props.ask : null))
const total = computed(() =>
  dependents.value ? dependents.value.action.length + dependents.value.dependents.length : 0,
)
const earliest = computed(() => (dependents.value ? Math.min(...dependents.value.action) : 0))

/** What to do instead, when the undo cannot go ahead. */
const message = computed(() => {
  const a = props.ask
  if (a?.kind === 'tooMany')
    return t('log.undo.tooMany', { max: fmt.num(MaxUndoTargets), seq: a.seq })
  if (a?.kind === 'rolledBack') return t('log.undo.rolledBack', { seq: a.seq })
  return ''
})

/** The seq a rollback "to before #seq" goes back to, or 0 when there is none to offer. */
const rollbackTo = computed(() => {
  const a = props.ask
  if (!props.canRollback) return 0
  if (a?.kind === 'tooMany') return a.seq - 1
  if (a?.kind === 'dependents' && a.round >= suggestRollbackFrom) return earliest.value - 1
  return 0
})

function onOpen(value: boolean) {
  open.value = value
  if (!value) emit('close')
}
</script>

<template>
  <AModal
    :open="open"
    :title="title"
    :close-label="t('log.undo.close')"
    size="md"
    icon="undo"
    :icon-tone="ask?.kind === 'dependents' ? 'warning' : 'accent'"
    :persistent="busy"
    @update:open="onOpen"
  >
    <div class="undo" data-test="undo-dialog">
      <template v-if="dependents">
        <p class="undo__text" data-test="undo-intro">
          {{
            dependents.round > 1
              ? t('log.undo.dependentsAgain')
              : t('log.undo.dependentsIntro', dependents.dependents.length)
          }}
        </p>
        <ol class="undo__list" data-test="undo-dependents">
          <li
            v-for="row in rows"
            :key="row.seq"
            class="undo__row"
            :data-test="`undo-dependent-${row.seq}`"
          >
            <div class="undo__head">
              <span v-if="row.actor" class="undo__actor">{{ row.actor }}</span>
              <span class="undo__seq a-num">#{{ row.seq }}</span>
            </div>
            <p v-for="(line, i) in row.lines" :key="i" class="undo__line">{{ line }}</p>
          </li>
        </ol>
        <div v-if="loading" class="undo__loading" aria-live="polite">
          <ASpinner :label="t('log.undo.loading')" />
        </div>
        <p
          v-if="dependents.round >= suggestRollbackFrom"
          class="undo__hint"
          data-test="undo-suggest-rollback"
        >
          {{ t('log.undo.suggestRollback', { seq: earliest }) }}
        </p>
      </template>
      <template v-else-if="ask">
        <p class="undo__text" data-test="undo-message">
          {{ message }}
        </p>
      </template>
    </div>

    <template v-if="ask" #footer>
      <AButtonRow :stack="460" align="end">
        <template v-if="dependents">
          <AButton variant="ghost" :disabled="busy" @click="onOpen(false)">
            {{ t('log.undo.cancel') }}
          </AButton>
          <AButton
            v-if="rollbackTo >= 1"
            variant="secondary"
            :disabled="busy"
            data-test="undo-open-rollback"
            @click="emit('rollback', rollbackTo)"
          >
            {{ t('log.undo.openRollback') }}
          </AButton>
          <AButton
            :loading="busy"
            :disabled="loading"
            data-test="undo-confirm"
            @click="emit('confirm')"
          >
            {{ t('log.undo.confirm', { n: fmt.num(total) }, total) }}
          </AButton>
        </template>
        <template v-else>
          <AButton variant="ghost" @click="onOpen(false)">{{ t('log.undo.close') }}</AButton>
          <AButton
            v-if="rollbackTo >= 1"
            data-test="undo-open-rollback"
            @click="emit('rollback', rollbackTo)"
          >
            {{ t('log.undo.openRollback') }}
          </AButton>
          <AButton
            v-if="ask.kind === 'rolledBack' && canRollback"
            data-test="undo-the-rollback"
            @click="emit('undoRollback', ask.seq)"
          >
            {{ t('log.undo.undoRollback', { seq: ask.seq }) }}
          </AButton>
        </template>
      </AButtonRow>
    </template>
  </AModal>
</template>

<style scoped>
.undo {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.undo__text,
.undo__hint {
  margin: 0;
}

.undo__hint {
  color: var(--color-text-2);
}

.undo__list {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  max-height: 320px;
  margin: 0;
  padding: 0;
  position: relative;
  overflow-y: auto;
  list-style: none;
}

.undo__row {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  padding: var(--space-2) var(--space-3);
  border-radius: var(--radius-md);
  background: var(--color-surface-2);
}

.undo__head {
  display: flex;
  align-items: baseline;
  gap: var(--space-2);
}

.undo__actor {
  font-weight: var(--font-weight-medium);
}

.undo__seq {
  margin-left: auto;
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
}

.undo__line {
  margin: 0;
  overflow-wrap: anywhere;
}

.undo__loading {
  display: flex;
  justify-content: center;
}
</style>
