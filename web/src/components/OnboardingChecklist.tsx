import { useId, useState } from 'react'
import { Link } from 'react-router'
import { useAgents, useRecentInjections } from '../api/queries'
import { useI18n } from '../i18n'
import { CopyButton } from './ui'

interface HarnessOption {
  id: 'claude-code' | 'codex' | 'gemini-cli'
  label: string
  command: string
}

const HARNESSES: readonly HarnessOption[] = [
  { id: 'claude-code', label: 'Claude Code', command: 'quipu install claude-code' },
  { id: 'codex', label: 'Codex CLI', command: 'quipu install codex' },
  { id: 'gemini-cli', label: 'Gemini CLI', command: 'quipu install gemini-cli' },
]

export interface OnboardingChecklistProps {
  projectName: string
  memoryCount: number
}

/**
 * Live 4-step activation checklist shown on the Memories empty state when a
 * writable project has no memories and no active search or filters.
 */
export function OnboardingChecklist({ projectName, memoryCount }: OnboardingChecklistProps) {
  const { t } = useI18n()
  const agents = useAgents()
  const recentInjections = useRecentInjections(1)
  const [selectedHarness, setSelectedHarness] = useState<HarnessOption['id']>('claude-code')
  const tabsId = useId()

  const agentCount = agents.data?.length ?? 0
  const hasAgent = agentCount > 0
  const hasMemories = memoryCount > 0
  const latestInjection = recentInjections.data?.[0]
  const hasInjection = Boolean(latestInjection)
  const injectionLink = latestInjection?.session_id ? `/injections/${encodeURIComponent(latestInjection.session_id)}` : '/injections'

  const completed = [true, hasAgent, hasMemories, hasInjection].filter(Boolean).length
  const total = 4
  const activeHarness = HARNESSES.find((h) => h.id === selectedHarness) ?? HARNESSES[0]!

  return (
    <section className="card onboarding" aria-labelledby={`${tabsId}-title`} data-testid="onboarding-checklist">
      <header className="onboarding-head">
        <div>
          <p className="onboarding-eyebrow">{t('onboarding.eyebrow')}</p>
          <h2 id={`${tabsId}-title`}>{t('onboarding.title')}</h2>
          <p className="muted small">{t('onboarding.intro', { project: projectName })}</p>
        </div>
        <span className={`onboarding-progress${completed === total ? ' is-complete' : ''}`} data-testid="onboarding-progress">
          {t('onboarding.progress', { done: completed, total })}
        </span>
      </header>

      <ol className="onboarding-steps">
        {/* Step 1: Service running */}
        <li className="onboarding-step is-done" data-step="service" data-done="true">
          <span className="onboarding-marker" aria-hidden="true">
            ✓
          </span>
          <div className="onboarding-step-body">
            <div className="onboarding-step-head">
              <h3>{t('onboarding.step1.title')}</h3>
              <span className="badge badge-green">{t('onboarding.statusDone')}</span>
            </div>
            <p className="muted small">{t('onboarding.step1.desc', { project: projectName })}</p>
          </div>
        </li>

        {/* Step 2: Connect a coding harness */}
        <li className={`onboarding-step${hasAgent ? ' is-done' : ''}`} data-step="harness" data-done={hasAgent ? 'true' : 'false'}>
          <span className="onboarding-marker" aria-hidden="true">
            {hasAgent ? '✓' : '02'}
          </span>
          <div className="onboarding-step-body">
            <div className="onboarding-step-head">
              <h3>{t('onboarding.step2.title')}</h3>
              {hasAgent ? <span className="badge badge-green">{t('onboarding.statusDone')}</span> : null}
            </div>
            {hasAgent ? (
              <div className="onboarding-step-row">
                <p className="muted small">
                  {agentCount === 1 ? t('onboarding.step2.connectedOne') : t('onboarding.step2.connected', { n: agentCount })}
                </p>
                <Link to="/agents" className="btn btn-sm">
                  {t('onboarding.step2.manageAgents')}
                </Link>
              </div>
            ) : (
              <>
                <p className="muted small">{t('onboarding.step2.desc')}</p>
                <div className="harness-tabs" role="tablist" aria-label={t('onboarding.step2.tabsLabel')}>
                  {HARNESSES.map((h) => {
                    const selected = h.id === activeHarness.id
                    return (
                      <button
                        key={h.id}
                        id={`${tabsId}-tab-${h.id}`}
                        type="button"
                        role="tab"
                        aria-selected={selected}
                        aria-controls={`${tabsId}-panel`}
                        className={`harness-tab${selected ? ' is-active' : ''}`}
                        onClick={() => setSelectedHarness(h.id)}
                      >
                        {h.label}
                      </button>
                    )
                  })}
                </div>
                <div
                  id={`${tabsId}-panel`}
                  role="tabpanel"
                  aria-labelledby={`${tabsId}-tab-${activeHarness.id}`}
                  className="cmd-box"
                  data-testid="onboarding-harness-cmd"
                >
                  <code className="mono">{activeHarness.command}</code>
                  <CopyButton text={activeHarness.command} className="btn-sm" />
                </div>
                <p className="small muted onboarding-note">
                  <Link to="/agents">{t('onboarding.step2.manageAgents')}</Link>
                </p>
              </>
            )}
          </div>
        </li>

        {/* Step 3: Seed initial memories */}
        <li className={`onboarding-step${hasMemories ? ' is-done' : ''}`} data-step="seed" data-done={hasMemories ? 'true' : 'false'}>
          <span className="onboarding-marker" aria-hidden="true">
            {hasMemories ? '✓' : '03'}
          </span>
          <div className="onboarding-step-body">
            <div className="onboarding-step-head">
              <h3>{t('onboarding.step3.title')}</h3>
              {hasMemories ? <span className="badge badge-green">{t('onboarding.statusDone')}</span> : null}
            </div>
            <p className="muted small">{t('onboarding.step3.desc')}</p>
            <div className="onboarding-paths">
              <div className="onboarding-path">
                <p className="onboarding-path-title">{t('onboarding.step3.bootstrapTitle')}</p>
                <p className="muted small">{t('onboarding.step3.bootstrapDesc')}</p>
                <div className="cmd-box" data-testid="onboarding-bootstrap-cmd">
                  <code className="mono">quipu bootstrap</code>
                  <CopyButton text="quipu bootstrap" className="btn-sm" />
                </div>
              </div>
              <div className="onboarding-path">
                <p className="onboarding-path-title">{t('onboarding.step3.importTitle')}</p>
                <p className="muted small">{t('onboarding.step3.importDesc')}</p>
                <div className="onboarding-path-action">
                  <Link to="/import-export" className="btn btn-sm">
                    {t('onboarding.step3.importAction')}
                  </Link>
                </div>
              </div>
              <div className="onboarding-path">
                <p className="onboarding-path-title">{t('onboarding.step3.newTitle')}</p>
                <p className="muted small">{t('onboarding.step3.newDesc')}</p>
                <div className="onboarding-path-action">
                  <Link to="/memories/new" className="btn btn-sm btn-primary">
                    {t('onboarding.step3.newAction')}
                  </Link>
                </div>
              </div>
            </div>
          </div>
        </li>

        {/* Step 4: See your first injection */}
        <li className={`onboarding-step${hasInjection ? ' is-done' : ''}`} data-step="injection" data-done={hasInjection ? 'true' : 'false'}>
          <span className="onboarding-marker" aria-hidden="true">
            {hasInjection ? '✓' : '04'}
          </span>
          <div className="onboarding-step-body">
            <div className="onboarding-step-head">
              <h3>{t('onboarding.step4.title')}</h3>
              {hasInjection ? <span className="badge badge-green">{t('onboarding.statusDone')}</span> : null}
            </div>
            <div className="onboarding-step-row">
              <p className="muted small">{hasInjection ? t('onboarding.step4.doneDesc') : t('onboarding.step4.desc')}</p>
              <Link to={injectionLink} className="btn btn-sm">
                {hasInjection ? t('onboarding.step4.inspectAction') : t('onboarding.step4.openAction')}
              </Link>
            </div>
          </div>
        </li>
      </ol>
    </section>
  )
}
