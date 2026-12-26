import { useEffect, useRef, useState } from 'react'
import type { FormEvent, ReactNode } from 'react'
import { Disclosure, ExpandControls, revealInvalid, useUnsavedChangesWarning } from './editor-ui'

type BoardType = { plugin: string; boardId: string; name?: string; datasourceType?: string; eventType?: string }
type Field = { description?: string; numeric?: boolean; enumValues?: string[]; unit?: string }
type Datasource = { id: string; type: string; alertTypes?: string[]; fields?: Record<string, Field> }
type Board = { source?: number; plugin: string; boardId: string; datasource?: string; config?: string }
type Regular = Board & { id?: string; durationSeconds?: number }
type Alert = Board & { minDurationSeconds?: number; maxDurationSeconds?: number }
type Condition = { datasource?: string; field?: string; equals?: boolean | string; lte?: number; gte?: number; all?: Condition[]; any?: Condition[] }
type Override = { source?: number; board: string; priority?: number; durationSeconds?: number; when: Condition }
type Settings = { boards: Regular[]; alertBoards: Alert[]; overrides: Override[] }
type View = Settings & {
  boardTypes: BoardType[]; alertTypes: BoardType[]; datasources: Datasource[]
  playlistReferences?: Record<string, string[]>; applied: boolean; reloadError?: string; restartFields?: string[]; warning?: string; unknownFields?: string[]
}
type Row = { key: number }
type DraftBoard<T> = T & Row & { json: string; fixedId?: boolean }
type Draft = { boards: DraftBoard<Regular>[]; alertBoards: DraftBoard<Alert>[]; overrides: (Override & Row)[] }

let lastKey = 0
const key = () => ++lastKey
const typeValue = (board: BoardType) => board.plugin && board.boardId ? JSON.stringify([board.plugin, board.boardId]) : ''

function draftFrom(view: View): Draft {
  function boardToDraft<T extends Board>(board: T): DraftBoard<T> {
    return { ...board, key: key(), json: board.config ?? '' }
  }
  return {
    boards: (view.boards ?? []).map(board => ({ ...boardToDraft(board), fixedId: !!board.id })),
    alertBoards: (view.alertBoards ?? []).map(boardToDraft),
    overrides: (view.overrides ?? []).map(rule => ({ ...rule, key: key() })),
  }
}

function settingsFrom(draft: Draft): Settings {
  function parseBoard<T extends Board>({ key: _, fixedId: __, json, config: original, ...board }: DraftBoard<T>) {
    if (!json.trim()) return board
    if (json === original) return { ...board, config: original }
    try {
      const config: unknown = JSON.parse(json)
      if (!config || typeof config !== 'object' || Array.isArray(config)) throw new Error()
      return { ...board, config: json }
    } catch {
      throw new Error(`Advanced configuration for ${board.plugin}/${board.boardId} must be a JSON object.`)
    }
  }
  return {
    boards: draft.boards.map(board => parseBoard<Regular>(board)),
    alertBoards: draft.alertBoards.map(board => parseBoard<Alert>(board)),
    overrides: draft.overrides.map(({ key: _, ...rule }) => rule),
  }
}

async function readView(response: Response): Promise<{ view: View; revision: string }> {
  if (!response.ok) {
    const body = await response.json().catch(() => null)
    throw new Error(body?.error ?? 'Could not open or save the boards.')
  }
  return { view: await response.json(), revision: response.headers.get('ETag') ?? '' }
}

export function BoardsEditor({ active }: { active: boolean }) {
  const [view, setView] = useState<View>()
  const [draft, setDraft] = useState<Draft>()
  const [revision, setRevision] = useState('')
  const [baseline, setBaseline] = useState('')
  const [loading, setLoading] = useState(true)
  const [saving, setSaving] = useState(false)
  const [section, setSection] = useState('regular')
  const [external, setExternal] = useState(false)
  const [error, setError] = useState('')
  const currentRevision = useRef('')

  function loadView(saved: View, etag: string) {
    const next = draftFrom(saved)
    currentRevision.current = etag
    setRevision(etag)
    setView(saved)
    setDraft(next)
    setBaseline(JSON.stringify(next))
    setExternal(false)
  }

  useEffect(() => {
    const request = new AbortController()
    void fetch('/api/boards', { signal: request.signal }).then(readView).then(({ view, revision }) => {
      if (!request.signal.aborted) loadView(view, revision)
    }).catch(error => {
      if (!request.signal.aborted) setError(error.message)
    }).finally(() => { if (!request.signal.aborted) setLoading(false) })
    return () => request.abort()
  }, [])

  useEffect(() => {
    if (!active || !revision || saving || loading) return
    let stopped = false
    let timer: number
    const abort = new AbortController()
    async function check() {
      try {
        const response = await fetch('/api/boards', { signal: AbortSignal.any([abort.signal, AbortSignal.timeout(5000)]) })
        if (stopped || currentRevision.current !== revision) return
        if (response.status === 409) {
          setExternal(true)
        } else if (response.ok) {
          const incoming = await readView(response)
          if (stopped || currentRevision.current !== revision) return
          setExternal(incoming.revision !== revision)
          setView(saved => saved && ({
            ...saved,
            applied: incoming.view.applied,
            reloadError: incoming.view.reloadError,
            restartFields: incoming.view.restartFields,
            warning: incoming.view.warning,
            unknownFields: incoming.view.unknownFields,
            ...(incoming.revision === revision && {
              boardTypes: incoming.view.boardTypes,
              alertTypes: incoming.view.alertTypes,
              datasources: incoming.view.datasources,
            }),
          }))
        }
      } catch {
        // Keep the draft if polling disconnects.
      } finally {
        if (!stopped) timer = window.setTimeout(check, 2000)
      }
    }
    timer = window.setTimeout(check, 2000)
    return () => {
      stopped = true
      window.clearTimeout(timer)
      abort.abort()
    }
  }, [active, revision, saving, loading])

  async function reload() {
    if (dirty && !window.confirm('Reloading discards unsaved changes. Continue?')) return
    setLoading(true)
    setError('')
    try {
      const { view, revision } = await readView(await fetch('/api/boards', { signal: AbortSignal.timeout(12000) }))
      loadView(view, revision)
    } catch (error) {
      setError(error instanceof Error ? error.message : 'Could not reload boards.')
    } finally { setLoading(false) }
  }

  async function save(event: FormEvent) {
    event.preventDefault()
    if (!draft || saving || external || view?.restartFields?.length) return
    for (const [category, rows] of [['regular', draft.boards], ['alerts', draft.alertBoards]] as const) {
      for (const board of rows) {
        if (!board.json.trim() || board.json === board.config) continue
        try {
          const config: unknown = JSON.parse(board.json)
          if (!config || typeof config !== 'object' || Array.isArray(config)) throw new Error()
        } catch {
          setSection(category)
          setError(`Advanced configuration for ${board.plugin}/${board.boardId} must be a JSON object.`)
          requestAnimationFrame(() => {
            const row = document.querySelector<HTMLElement>(`[data-board-key="${board.key}"]`)
            row?.querySelectorAll('details').forEach(details => { details.open = true })
            row?.querySelector('textarea')?.focus()
          })
          return
        }
      }
    }
    setSaving(true)
    setError('')
    try {
      const response = await fetch('/api/boards', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json', 'If-Match': revision },
        body: JSON.stringify(settingsFrom(draft)),
        signal: AbortSignal.timeout(12000),
      })
      if (response.status === 412) setExternal(true)
      const result = await readView(response)
      loadView(result.view, result.revision)
    } catch (error) {
      setError(error instanceof Error ? error.message : 'Could not save boards.')
    } finally { setSaving(false) }
  }

  function update<K extends keyof Draft>(section: K, rows: Draft[K]) {
    setDraft(current => current && ({ ...current, [section]: rows }))
  }

  const dirty = draft !== undefined && JSON.stringify(draft) !== baseline
  useUnsavedChangesWarning(dirty)
  const needsRestart = view?.restartFields?.join(', ')
  const sources = view?.datasources ?? []
  const boards = view?.boardTypes ?? []
  const alerts = view?.alertTypes ?? []
  const targets = draft?.boards.filter(board => board.id) ?? []
  const conditionSources = sources.filter(source => Object.keys(source.fields ?? {}).length > 0)

  return (
    <section className="controls" aria-labelledby="boards-page-heading">
      <h1 id="boards-page-heading">Boards</h1>
      {(error || needsRestart || external || view?.reloadError) && (
        <div className="editor-notice" role="status">
          {error && <p>{error}</p>}
          {needsRestart && <p>Restart required for changes to {needsRestart}. Board saves are paused.</p>}
          {external && <p>config.json changed. Reload the saved boards to continue. Reloading replaces this draft.</p>}
          {view?.reloadError && <p>The latest config was rejected. {view.reloadError}</p>}
        </div>
      )}
      {draft && view ? (
        <form onSubmit={save} onInvalidCapture={event => revealInvalid(event, setSection, setError)} className="editor boards-editor">
          <fieldset disabled={saving || loading || !!needsRestart}>
            <nav className="editor-tabs" aria-label="Board categories">
              {[['regular', 'Regular boards'], ['alerts', 'Alert boards'], ['overrides', 'Override rules']].map(([value, label]) => <button type="button" key={value} className="secondary" aria-current={section === value ? 'page' : undefined} onClick={() => setSection(value)}>{label}</button>)}
            </nav>
            <div hidden={section !== 'regular'} data-editor-section="regular"><EditorList title="Regular boards" singular="board" rows={draft.boards} change={rows => update('boards', rows)}
              add={boards.length ? () => ({ key: key(), id: '', plugin: '', boardId: '', json: '' }) : undefined}
              empty={boards.length ? 'No regular boards configured.' : 'No board types are available from loaded plugins.'}
              render={(board, change) => <>
                <div className="editor-grid boards-fields">
                  <label>Board ID
                    <input value={board.id ?? ''} readOnly={board.fixedId} required={board.source === undefined}
                      onChange={event => {
                        const id = event.target.value
                        setDraft(current => current && ({
                          ...current,
                          boards: current.boards.map(entry => entry.key === board.key ? { ...entry, id } : entry),
                          overrides: board.id ? current.overrides.map(rule => rule.board === board.id ? { ...rule, board: id } : rule) : current.overrides,
                        }))
                      }} />
                  </label>
                  <Seconds label="Duration (seconds; 0 is indefinite)" value={board.durationSeconds} change={durationSeconds => change({ durationSeconds })} />
                </div>
                <BoardFields board={board} types={boards} sources={sources} change={change} />
              </>}
              summary={board => `${board.id || 'Untitled board'} · ${boards.find(type => type.plugin === board.plugin && type.boardId === board.boardId)?.name || board.boardId || 'Choose type'} · ${board.datasource || 'Automatic datasource'} · ${board.durationSeconds === undefined ? '10s (default)' : board.durationSeconds === 0 ? 'Indefinite' : `${board.durationSeconds}s`}`}
              blocked={board => {
                if (!board.id) return
                const playlists = view.playlistReferences?.[board.id] ?? []
                const rules = draft.overrides.flatMap((rule, index) => rule.board === board.id ? [index + 1] : [])
                if (!playlists.length && !rules.length) return
                return <>
                  {playlists.length > 0 && <p>Remove references to this board from <a href="#playlists">Playlists</a> ({playlists.join(', ')}) before deleting it.</p>}
                  {rules.length > 0 && <p>Retarget or remove override {rules.length === 1 ? 'rule' : 'rules'} {rules.join(', ')} in Override rules before deleting this board.</p>}
                </>
              }} /></div>
            <div hidden={section !== 'alerts'} data-editor-section="alerts"><EditorList title="Alert boards" singular="alert board" rows={draft.alertBoards} change={rows => update('alertBoards', rows)}
              add={alerts.length ? () => ({ key: key(), plugin: '', boardId: '', datasource: '', json: '' }) : undefined}
              empty={alerts.length ? 'No alert boards configured.' : 'No alert board types are available from loaded plugins.'}
              summary={board => `${alerts.find(type => type.plugin === board.plugin && type.boardId === board.boardId)?.name || board.boardId || 'Choose type'} · ${board.datasource || 'Choose datasource'}`}
              render={(board, change) => <>
                <BoardFields board={board} types={alerts} sources={sources} change={change} alert />
                <div className="editor-grid boards-fields">
                  <Seconds min={1} label="Minimum duration (seconds)" value={board.minDurationSeconds} change={minDurationSeconds => change({ minDurationSeconds })} />
                  <Seconds min={1} label="Maximum duration (seconds)" value={board.maxDurationSeconds} change={maxDurationSeconds => change({ maxDurationSeconds })} />
                </div>
              </>} /></div>
            <div hidden={section !== 'overrides'} data-editor-section="overrides"><EditorList<Override & Row> title="Saved override rules" singular="override rule" rows={draft.overrides} change={rows => update('overrides', rows)}
              add={targets.length && conditionSources.length ? () => ({ key: key(), board: '', when: {} }) : undefined}
              empty={!targets.length ? 'Give a regular board an ID to use it in a rule.' : !conditionSources.length ? 'Override rules require a running datasource that exposes scheduling fields.' : 'No override rules configured.'}
              summary={rule => `${rule.board || 'Choose board'} · Priority ${rule.priority ?? 0} · ${rule.when.field ? `${rule.when.datasource || 'Datasource'} / ${rule.when.field}` : rule.when.all ? 'Match all conditions' : rule.when.any ? 'Match any condition' : 'Configure condition'}`}
              render={(rule, change) => <>
                <div className="editor-grid boards-fields">
                  <label>Target board
                    <select required value={rule.board} onChange={event => change({ board: event.target.value })}>
                      <option value="">Choose a board</option>
                      <Unavailable value={rule.board} available={targets.some(board => board.id === rule.board)} />
                      {targets.map(board => <option key={board.key} value={board.id}>{board.id}</option>)}
                    </select>
                  </label>
                  <label>Priority
                    <input type="number" step="1" value={rule.priority ?? ''} placeholder="0" onChange={event => change({ priority: event.target.value === '' ? undefined : event.target.valueAsNumber })} />
                  </label>
                  <Seconds min={1} label="Duration (seconds)" value={rule.durationSeconds} change={durationSeconds => change({ durationSeconds })} />
                </div>
                <ConditionEditor condition={rule.when} sources={conditionSources} change={when => change({ when })} />
              </>} /></div>
          </fieldset>
          <div className="editor-save">
            <div aria-live="polite" className="editor-save-status">
              {saving ? 'Saving…' : dirty ? 'Unsaved changes' : external ? 'File changed' : needsRestart || view.reloadError ? '' : view.applied ? 'Saved and applied' : 'Saved · waiting for scheduler'}
              {view.warning && <p>{view.warning}</p>}
              {!!view.unknownFields?.length && <p>Unknown configuration fields are ignored: {view.unknownFields.join(', ')}. Check spelling or the UDB version.</p>}
            </div>
            <button type="button" className="secondary" disabled={loading || saving} onClick={() => void reload()}>Reload</button>
            <button className="primary" disabled={!dirty || saving || loading || external || !!needsRestart}>Save boards</button>
          </div>
        </form>
      ) : loading ? <p role="status">Loading boards…</p> : <button type="button" className="secondary" onClick={() => void reload()}>Reload</button>}
    </section>
  )
}

function EditorList<T extends Row>({ title, singular, rows, change, add, empty, render, blocked, summary }: {
  title: string; singular: string; rows: T[]; change: (rows: T[]) => void; add?: () => T; empty: string
  summary: (row: T) => string; render: (row: T, update: (values: Partial<T>) => void) => ReactNode; blocked?: (row: T) => ReactNode
}) {
  const [newKey, setNewKey] = useState<number>()
  function move(index: number, direction: number) {
    const order = [...rows]
    const next = index + direction
    order[index] = rows[next]
    order[next] = rows[index]
    change(order)
  }
  return (
    <section className="panel editor-panel" aria-label={title} data-disclosure-list>
      <div className="editor-section-heading">
        <h2>{title}</h2>
        <button type="button" className="secondary" disabled={!add} onClick={() => { if (add) { const row = add(); setNewKey(row.key); change([...rows, row]) } }}>Add {singular}</button>
      </div>
      {rows.length > 0 && <ExpandControls />}
      {!rows.length && <p className="editor-muted">{empty}</p>}
      {rows.map((row, index) => {
        const label = `${singular} ${index + 1}`
        const reason = blocked?.(row)
        return (
          <div key={row.key} data-board-key={row.key} className="editor-row boards-row" role="group" aria-label={label}>
            <Disclosure summary={summary(row)} initialOpen={row.key === newKey}>
              {render(row, values => change(rows.map(entry => entry.key === row.key ? { ...entry, ...values } : entry)))}
            </Disclosure>
            {reason && <div className="editor-muted boards-dependencies">{reason}</div>}
            <div className="editor-row-actions">
              <button type="button" className="text-button" aria-label={`Move ${label} up`} disabled={index === 0} onClick={() => move(index, -1)}>↑</button>
              <button type="button" className="text-button" aria-label={`Move ${label} down`} disabled={index === rows.length - 1} onClick={() => move(index, 1)}>↓</button>
              <button type="button" className="text-button remove" aria-label={`Remove ${label}`} disabled={!!reason} onClick={() => change(rows.filter(entry => entry.key !== row.key))}>Remove</button>
            </div>
          </div>
        )
      })}
    </section>
  )
}

function Unavailable({ value, available, label }: { value?: string; available: boolean; label?: string }) {
  return value && !available ? <option value={value}>{label ?? value} (unavailable)</option> : null
}

function Seconds({ label, value, min = 0, change }: { label: string; value?: number; min?: number; change: (value?: number) => void }) {
  return (
    <label>{label}
      <input type="number" min={min} step="1" max="9223372036" placeholder="Default" value={value ?? ''}
        onChange={event => change(event.target.value === '' ? undefined : event.target.valueAsNumber)} />
    </label>
  )
}

function BoardFields<T extends DraftBoard<Regular> | DraftBoard<Alert>>({ board, types, sources, change, alert }: {
  board: T; types: BoardType[]; sources: Datasource[]; change: (values: Pick<T, 'plugin' | 'boardId' | 'datasource'> | Pick<T, 'json'>) => void; alert?: boolean
}) {
  function compatible(type?: BoardType) {
    if (!type) return []
    if (alert) {
      return sources.filter(source => type.eventType ? source.alertTypes?.includes(type.eventType) : source.alertTypes?.length)
    }
    return type.datasourceType ? sources.filter(source => source.type === type.datasourceType) : []
  }
  const value = typeValue(board)
  const selected = types.find(type => typeValue(type) === value)
  const options = compatible(selected)
  const automatic = !alert && options.length === 1
  const needsSource = !!(alert || selected?.datasourceType)
  return (
    <>
      <div className="editor-grid boards-fields">
        <label>{alert ? 'Alert board type' : 'Board type'}
          <select required value={value} onChange={event => {
            const type = types.find(type => typeValue(type) === event.target.value)
            const matches = compatible(type)
            change({ plugin: type?.plugin ?? '', boardId: type?.boardId ?? '',
              datasource: matches.some(source => source.id === board.datasource) ? board.datasource :
                alert && matches.length === 1 ? matches[0].id : '' })
          }}>
            <option value="">Choose a type</option>
            <Unavailable value={value} available={!!selected} label={`${board.plugin} / ${board.boardId}`} />
            {types.map(type => <option key={typeValue(type)} value={typeValue(type)}>{type.name || type.boardId} · {type.plugin}</option>)}
          </select>
        </label>
        <label>Datasource
          <select value={board.datasource ?? ''} required={needsSource && !automatic}
            disabled={!needsSource && !!selected && !board.datasource}
            onChange={event => change({ plugin: board.plugin, boardId: board.boardId, datasource: event.target.value })}>
            <option value="">{automatic ? `Automatic · ${options[0].id}` : needsSource ? 'Choose a datasource' : 'None'}</option>
            <Unavailable value={board.datasource} available={options.some(source => source.id === board.datasource)} />
            {options.map(source => <option key={source.id} value={source.id}>{source.id}</option>)}
          </select>
          {selected && needsSource && !options.length && <span>No compatible running datasource</span>}
        </label>
      </div>
      <details>
        <summary>Advanced configuration</summary>
        <label>JSON object
          <textarea rows={4} spellCheck={false} value={board.json} placeholder="{}" onChange={event => change({ json: event.target.value })} />
        </label>
      </details>
    </>
  )
}

function ConditionEditor({ condition, sources, change }: { condition: Condition; sources: Datasource[]; change: (condition: Condition) => void }) {
  const mode = condition.all !== undefined ? 'all' : condition.any !== undefined ? 'any' : 'comparison'
  const group = condition.all ?? condition.any
  const source = sources.find(source => source.id === condition.datasource)
  const fields = source?.fields ?? {}
  const field = condition.field && Object.hasOwn(fields, condition.field) ? fields[condition.field] : undefined
  const operator = condition.lte !== undefined ? 'lte' : condition.gte !== undefined ? 'gte' : 'equals'
  const operand = condition[operator]
  const comparison = { datasource: condition.datasource, field: condition.field }
  const numeric = field?.numeric ?? operator !== 'equals'
  const enums = field?.enumValues
  const boolean = field ? !enums?.length : typeof operand === 'boolean'

  function initialValue(field?: Field) {
    if (field?.numeric) return { lte: 0 }
    return { equals: field?.enumValues?.[0] ?? true }
  }

  return (
    <div className="board-condition" role="group" aria-label="Condition">
      <label>Condition
        <select value={mode} onChange={event => {
          if (event.target.value === 'all') change({ all: group?.length ? group : [condition] })
          else if (event.target.value === 'any') change({ any: group?.length ? group : [condition] })
          else change({})
        }}>
          <option value="comparison">Compare a field</option>
          <option value="all">Match all conditions</option>
          <option value="any">Match any condition</option>
        </select>
      </label>
      {group ? (
        <>
          {group.map((child, index) => <div className="board-condition-child" key={index}>
            <ConditionEditor condition={child} sources={sources} change={value => change({ [mode]: group.map((entry, position) => position === index ? value : entry) })} />
            <button type="button" className="text-button remove" disabled={group.length === 1} onClick={() => change({ [mode]: group.filter((_, position) => position !== index) })}>Remove condition</button>
          </div>)}
          <button type="button" className="secondary" onClick={() => change({ [mode]: [...group, {}] })}>Add condition</button>
        </>
      ) : (
        <div className="editor-grid boards-fields">
          <label>Datasource
            <select required value={condition.datasource ?? ''} onChange={event => change({ datasource: event.target.value })}>
              <option value="">Choose a datasource</option>
              <Unavailable value={condition.datasource} available={!!source} />
              {sources.map(source => <option key={source.id} value={source.id}>{source.id}</option>)}
            </select>
          </label>
          <label>Field
            <select required value={condition.field ?? ''} onChange={event => {
              const field = event.target.value
              change({ datasource: condition.datasource, field, ...initialValue(fields[field]) })
            }}>
              <option value="">Choose a field</option>
              <Unavailable value={condition.field} available={!!field} />
              {Object.keys(fields).sort().map(field => <option key={field}>{field}</option>)}
            </select>
            {field?.description && <span>{field.description}</span>}
          </label>
          {condition.field && <>
            <label>Operator
              <select value={operator} onChange={event => change({ ...comparison, [event.target.value]: typeof operand === 'number' ? operand : 0 })}>
                {numeric ? <><option value="lte">At most (≤)</option><option value="gte">At least (≥)</option></> : <option value="equals">Equals</option>}
              </select>
            </label>
            <label>{field?.unit ? `Value (${field.unit})` : 'Value'}
              {numeric ? (
                <input required type="number" step="any" value={typeof operand === 'number' && Number.isFinite(operand) ? operand : ''}
                  onChange={event => change({ ...comparison, [operator]: event.target.valueAsNumber })} />
              ) : boolean || enums?.length ? (
                <select required value={String(operand ?? '')} onChange={event => change({ ...comparison, equals: boolean ? event.target.value === 'true' : event.target.value })}>
                  {boolean ? <><option value="true">True</option><option value="false">False</option></> : enums?.map(value => <option key={value}>{value}</option>)}
                </select>
              ) : (
                <input required value={String(operand ?? '')} onChange={event => change({ ...comparison, equals: event.target.value })} />
              )}
            </label>
          </>}
        </div>
      )}
    </div>
  )
}
