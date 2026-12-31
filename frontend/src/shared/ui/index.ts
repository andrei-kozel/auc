/** Public API of the auc design system. Import from '@/shared/ui'. */
export { default as AAvatar } from './components/AAvatar/AAvatar.vue'
export { default as AAvatarGroup } from './components/AAvatar/AAvatarGroup.vue'
export { initials } from './components/AAvatar/initials'
export { default as ABadge } from './components/ABadge/ABadge.vue'
export { default as ABanner } from './components/ABanner/ABanner.vue'
export { default as AButton } from './components/AButton/AButton.vue'
export { default as ACard } from './components/ACard/ACard.vue'
export { default as ACheckbox } from './components/ACheckbox/ACheckbox.vue'
export { default as AChip } from './components/AChip/AChip.vue'
export { default as AEmptyState } from './components/AEmptyState/AEmptyState.vue'
export { default as AIcon } from './components/AIcon/AIcon.vue'
export { default as AIconButton } from './components/AIconButton/AIconButton.vue'
export { default as AInput } from './components/AInput/AInput.vue'
export { default as ALogo } from './components/ALogo/ALogo.vue'
export { default as AModal } from './components/AModal/AModal.vue'
export { default as APopover } from './components/APopover/APopover.vue'
export { default as AProgress } from './components/AProgress/AProgress.vue'
export { default as AScore } from './components/AScore/AScore.vue'
export {
  scoreBand,
  defaultThresholds,
  type ScoreBand,
  type ScoreThresholds,
} from './components/AScore/score'
export { default as ASegmented } from './components/ASegmented/ASegmented.vue'
export { default as ASelect } from './components/ASelect/ASelect.vue'
export { default as ASkeleton } from './components/ASkeleton/ASkeleton.vue'
export { default as ASlider } from './components/ASlider/ASlider.vue'
export { default as AConsoleLogo } from './components/AConsoleLogo/AConsoleLogo.vue'
export { default as ASourceBadge } from './components/ASourceBadge/ASourceBadge.vue'
export { default as ASpinner } from './components/ASpinner/ASpinner.vue'
export { default as AStatusPill } from './components/AStatusPill/AStatusPill.vue'
export { default as AStepper } from './components/AStepper/AStepper.vue'
export { default as ASwitch } from './components/ASwitch/ASwitch.vue'
export { default as ATable } from './components/ATable/ATable.vue'
export { default as ATd } from './components/ATable/ATd.vue'
export { default as ATh } from './components/ATable/ATh.vue'
export { default as ATr } from './components/ATable/ATr.vue'
export { default as ATabs } from './components/ATabs/ATabs.vue'
export { default as ATextarea } from './components/ATextarea/ATextarea.vue'
export { default as ATimer } from './components/ATimer/ATimer.vue'
export { formatDuration } from './components/ATimer/formatDuration'
export { default as AToast } from './components/AToast/AToast.vue'
export { default as AToastRegion } from './components/AToast/AToastRegion.vue'
export { useToast, type ToastOptions, type ToastTone } from './components/AToast/useToast'
export { default as ATooltip } from './components/ATooltip/ATooltip.vue'
export { icons, iconNames, type IconName } from './icons/icons'
export {
  initTheme,
  setDefaultThemePreference,
  useTheme,
  type ThemePreference,
} from './composables/useTheme'
export { useFocusRecovery } from './composables/useFocusRecovery'
export { useReducedMotion } from './composables/useReducedMotion'
export * from './tokens'
export type { Tone, StatusTone as BannerTone, ControlSize } from './components/types'
