import { useEffect, useRef, useState } from 'react'
import type { FormEvent } from 'react'
import { Disclosure, ExpandControls, revealInvalid, useUnsavedChangesWarning } from './editor-ui'

type BoardOption = { id: string; name: string; durationSeconds: number }
type Visit = { source?: number; conditional?: boolean; board: string; durationSeconds?: number }
type Window = { source?: number; days?: string[]; start: string; end: string }
type Playlist = { source?: number; conditional?: boolean; id: string; priority: number; windows: Window[] | null; boards: Visit[] }
type Settings = { defaultPlaylist: string; playlists: Playlist[] }
type View = Settings & { boards: BoardOption[]; timezone: string; applied: boolean; reloadError?: string; restartFields?: string[]; warning?: string; unknownFields?: string[] }
type DraftPlaylist = Omit<Playlist, 'boards' | 'windows'> & { key: number; boards: (Visit & { key: number })[]; windows: (Window & { key: number })[] }
type Draft = { defaultKey?: number; playlists: DraftPlaylist[] }

const days = ['sun', 'mon', 'tue', 'wed', 'thu', 'fri', 'sat']
let lastKey = 0
const key = () => ++lastKey

function draftFrom(view: View): Draft {
  const playlists = view.playlists.map(playlist => ({
    ...playlist, key: key(),
    boards: playlist.boards.map(visit => ({ ...visit, key: key() })),
    windows: (playlist.windows ?? []).map(window => ({ ...window, key: key() })),
  }))
  return { defaultKey: playlists.find(playlist => playlist.id === view.defaultPlaylist)?.key, playlists }
}

function settingsFrom(draft: Draft): Settings {
  return {
    defaultPlaylist: draft.playlists.find(playlist => playlist.key === draft.defaultKey)?.id ?? '',
    playlists: draft.playlists.map(({ key: _, boards, windows, ...playlist }) => ({
      ...playlist,
      boards: boards.map(({ key: _, ...visit }) => visit),
      windows: windows.map(({ key: _, ...window }) => window),
    })),
  }
}

async function readView(response: Response): Promise<{ view: View; revision: string }> {
  if (!response.ok) {
    const body = await response.json().catch(() => null)
    throw new Error(body?.error ?? 'Could not open the saved playlists.')
  }
  return { view: await response.json(), revision: response.headers.get('ETag') ?? '' }
}

export function PlaylistEditor({ active }: { active: boolean }) {
  const [view, setView] = useState<View>()
  const [draft, setDraft] = useState<Draft>()
  const [revision, setRevision] = useState('')
  const [baseline, setBaseline] = useState('')
  const [selected, setSelected] = useState<number>()
  const [loading, setLoading] = useState(true)
  const [saving, setSaving] = useState(false)
  const [external, setExternal] = useState(false)
  const [error, setError] = useState('')
  const currentRevision = useRef('')

  function loadView(saved: View, etag: string, retainIndex = -1) {
    const next = draftFrom(saved)
    currentRevision.current = etag
    setRevision(etag)
    setView(saved)
    setDraft(next)
    setBaseline(JSON.stringify(settingsFrom(next)))
    setSelected(next.playlists[retainIndex]?.key)
    setExternal(false)
  }

  useEffect(() => {
    const request = new AbortController()
    void fetch('/api/playlists', { signal: request.signal }).then(readView).then(({ view, revision }) => {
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
        const response = await fetch('/api/playlists', { signal: abort.signal })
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
            ...(incoming.revision === revision && { boards: incoming.view.boards }),
          }))
        }
      } catch {
        // A later check can reconnect without disturbing the draft.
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
      const { view, revision } = await readView(await fetch('/api/playlists', { signal: AbortSignal.timeout(12000) }))
      loadView(view, revision)
    } catch (error) {
      setError(error instanceof Error ? error.message : 'Could not reload playlists.')
    } finally { setLoading(false) }
  }

  async function save(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (!draft || saving || external || view?.restartFields?.length) return
    const invalid = draft.playlists.find(playlist => !playlist.id.trim() || playlist.windows.some(window => !window.start || !window.end))
    if (invalid) {
      const form = event.currentTarget
      setSelected(invalid.key)
      setError(`Check the name and weekly windows for ${invalid.id || 'the untitled playlist'}.`)
      requestAnimationFrame(() => {
        const field = form.querySelector<HTMLInputElement>('input:invalid')
        field?.closest('details')?.setAttribute('open', '')
        field?.focus()
      })
      return
    }
    setSaving(true)
    setError('')
    try {
      const response = await fetch('/api/playlists', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json', 'If-Match': revision },
        body: JSON.stringify(settingsFrom(draft)),
        signal: AbortSignal.timeout(12000),
      })
      if (response.status === 412) setExternal(true)
      const result = await readView(response)
      loadView(result.view, result.revision, draft.playlists.findIndex(playlist => playlist.key === selected))
    } catch (error) {
      setError(error instanceof Error ? error.message : 'Could not save playlists.')
    } finally { setSaving(false) }
  }

  const current = draft?.playlists.find(playlist => playlist.key === selected)
  const dirty = draft !== undefined && JSON.stringify(settingsFrom(draft)) !== baseline
  useUnsavedChangesWarning(dirty)
  const boardOptions = view?.boards ?? []
  const needsRestart = view?.restartFields?.length ? view.restartFields.join(', ') : ''

  function changePlaylist(change: (playlist: DraftPlaylist) => DraftPlaylist) {
    setDraft(draft => draft && ({
      ...draft,
      playlists: draft.playlists.map(playlist => playlist.key === selected ? change(playlist) : playlist),
    }))
  }

  function addPlaylist() {
    if (!draft) return
    let number = 1
    while (draft.playlists.some(playlist => playlist.id === `Playlist ${number}`)) number++
    const playlist = { key: key(), id: `Playlist ${number}`, priority: 0, boards: [], windows: [] }
    setDraft({ ...draft, playlists: [...draft.playlists, playlist] })
    setSelected(playlist.key)
  }

  function removePlaylist() {
    if (!draft || !current) return
    const next = draft.playlists.filter(playlist => playlist.key !== current.key)
    setDraft({ defaultKey: draft.defaultKey === current.key ? undefined : draft.defaultKey, playlists: next })
    setSelected(undefined)
  }

  return (
    <section aria-labelledby="playlist-heading" className="controls">
      <h1 id="playlist-heading">Playlists</h1>
      {(error || needsRestart || external || view?.reloadError) && (
        <div className="editor-notice" role="status">
          {error && <p>{error}</p>}
          {needsRestart && <p>Restart required for changes to {needsRestart}. Playlist saves are paused.</p>}
          {external && <p>config.json changed. Reload the saved playlists to continue. Reloading replaces this draft.</p>}
          {view?.reloadError && <p>The latest config was rejected. {view.reloadError}</p>}
        </div>
      )}
      {draft && view ? (
        <form onSubmit={save} onInvalidCapture={event => revealInvalid(event, undefined, setError)} className="editor">
          <fieldset disabled={saving || loading || !!needsRestart}>
            {!current && <div className="panel editor-summary">
              <label>Default playlist
                <select value={draft.defaultKey ?? ''} onChange={event => setDraft({ ...draft, defaultKey: Number(event.target.value) || undefined })}>
                  <option value="">Use configured board order</option>
                  {draft.playlists.map(playlist => <option key={playlist.key} value={playlist.key}>{playlist.id || 'Untitled playlist'}</option>)}
                </select>
              </label>
              <div className="editor-timezone"><span>Schedule timezone</span><strong>{view.timezone || 'Pi local time'}</strong></div>
            </div>}

            <div className="panel editor-panel">
              <div className="editor-section-heading">
                {current ? <button type="button" className="text-button" onClick={() => setSelected(undefined)}>← All playlists</button> : <h2>Playlists</h2>}
                <button type="button" className="secondary" onClick={addPlaylist}>New playlist</button>
              </div>
              {!current && draft.playlists.map(playlist => <button type="button" className="playlist-choice" key={playlist.key} onClick={() => setSelected(playlist.key)}>
                <strong>{playlist.id || 'Untitled playlist'}{draft.defaultKey === playlist.key ? ' · Default' : ''}</strong>
                <span>{playlist.boards.length} boards · {playlist.windows.length} windows</span>
              </button>)}
              {!current && !draft.playlists.length && <p className="editor-muted">Add a playlist to organize your configured boards.</p>}
              {current && (
                <>
                  <div className="editor-grid">
                    <label>Playlist name<input required value={current.id} onChange={event => {
                      const id = event.target.value
                      changePlaylist(playlist => ({ ...playlist, id }))
                    }} /></label>
                    <label>Priority<input type="number" required step="1" value={current.priority} onChange={event => {
                      const value = Number(event.target.value)
                      changePlaylist(playlist => ({ ...playlist, priority: value }))
                    }} /></label>
                  </div>
                  {current.conditional && <p className="editor-muted">This playlist has a condition configured in config.json.</p>}
                  <VisitList playlist={current} options={boardOptions} change={changePlaylist} />
                  <WindowList playlist={current} change={changePlaylist} />
                  <button type="button" className="text-button remove" onClick={removePlaylist}>Remove playlist</button>
                </>
              )}
            </div>
          </fieldset>
          <div className="editor-save">
            <div aria-live="polite" className="editor-save-status">
              {saving ? 'Saving…' : dirty ? 'Unsaved changes' : external ? 'File changed' : needsRestart || view.reloadError ? '' : view.applied ? 'Saved and applied' : 'Saved · waiting for scheduler'}
              {view.warning && <p>{view.warning}</p>}
              {!!view.unknownFields?.length && <p>Unknown configuration fields are ignored: {view.unknownFields.join(', ')}. Check spelling or the UDB version.</p>}
            </div>
            <button type="button" className="secondary" disabled={loading || saving} onClick={() => void reload()}>Reload</button>
            <button className="primary" disabled={!dirty || saving || loading || external || !!needsRestart}>Save playlists</button>
          </div>
        </form>
      ) : loading ? <p role="status">Loading playlists…</p> : <button type="button" className="secondary" onClick={() => void reload()}>Reload</button>}
    </section>
  )
}

type EditorPart = { playlist: DraftPlaylist; change: (update: (playlist: DraftPlaylist) => DraftPlaylist) => void }

function VisitList({ playlist, options, change }: EditorPart & { options: BoardOption[] }) {
  const [newKey, setNewKey] = useState<number>()
  function move(index: number, direction: number) {
    change(playlist => {
      const boards = [...playlist.boards]
      const next = index + direction
      const moved = boards[index]
      boards[index] = boards[next]
      boards[next] = moved
      return { ...playlist, boards }
    })
  }

  return (
    <section className="editor-section" aria-labelledby="boards-heading" data-disclosure-list>
      <div className="editor-section-heading"><h2 id="boards-heading">Boards</h2>
        <button type="button" className="secondary" disabled={!options.length} onClick={() => { const newVisit = { key: key(), board: options[0].id }; setNewKey(newVisit.key); change(playlist => ({ ...playlist, boards: [...playlist.boards, newVisit] })) }}>Add board</button>
      </div>
      {playlist.boards.length > 0 && <ExpandControls />}
      {!options.length && <p className="editor-muted">Give an initialized board an ID in config.json to add it to a playlist.</p>}
      {options.length > 0 && playlist.boards.length === 0 && <p className="editor-muted">Add at least one board to this playlist.</p>}
      {playlist.boards.map((visit, index) => {
        const boardOption = options.find(board => board.id === visit.board)
        const name = `${visit.board}, position ${index + 1}`
        function update(values: Partial<Visit>) {
          change(playlist => ({ ...playlist, boards: playlist.boards.map(board => board.key === visit.key ? { ...board, ...values } : board) }))
        }
        return (
          <div className="editor-row" key={visit.key}>
            <Disclosure initialOpen={visit.key === newKey} summary={`${boardOption?.name || visit.board || 'Choose board'} · ${visit.durationSeconds === undefined ? 'Board duration' : visit.durationSeconds === 0 ? 'Indefinite' : `${visit.durationSeconds}s`}${visit.conditional ? ' · Conditional' : ''}`}>
            <div className="editor-grid editor-visit-fields">
              <label>Board {index + 1}
                <select value={visit.board} onChange={event => update({ board: event.target.value })}>
                  {!boardOption && <option value={visit.board}>{visit.board} (unavailable)</option>}
                  {options.map(board => <option key={board.id} value={board.id}>{board.name} · {board.id}</option>)}
                </select>
              </label>
              <label>Duration (seconds)
                <input type="number" min="0" step="1" max="9223372036" value={visit.durationSeconds ?? ''}
                  placeholder={boardOption ? (boardOption.durationSeconds === 0 ? 'Default (indefinite)' : `Default (${boardOption.durationSeconds}s)`) : 'Board default'}
                  onChange={event => update({ durationSeconds: event.target.value === '' ? undefined : event.target.valueAsNumber })} />
              </label>
            </div>
            </Disclosure>
            <div className="editor-row-actions">
              {visit.conditional && <span className="editor-muted">Conditional visit</span>}
              <button type="button" className="text-button" aria-label={`Move ${name} up`} disabled={index === 0} onClick={() => move(index, -1)}>↑</button>
              <button type="button" className="text-button" aria-label={`Move ${name} down`} disabled={index + 1 === playlist.boards.length} onClick={() => move(index, 1)}>↓</button>
              <button type="button" className="text-button remove" aria-label={`Remove ${name}`} onClick={() => change(playlist => ({ ...playlist, boards: playlist.boards.filter(board => board.key !== visit.key) }))}>Remove</button>
            </div>
          </div>
        )
      })}
    </section>
  )
}

function WindowList({ playlist, change }: EditorPart) {
  const [newKey, setNewKey] = useState<number>()
  return (
    <section className="editor-section" aria-labelledby="windows-heading" data-disclosure-list>
      <div className="editor-section-heading"><h2 id="windows-heading">Weekly windows</h2>
        <button type="button" className="secondary" onClick={() => { const window = { key: key(), start: '07:00', end: '09:00' }; setNewKey(window.key); change(playlist => ({ ...playlist, windows: [...playlist.windows, window] })) }}>Add window</button>
      </div>
      {playlist.windows.length > 0 && <ExpandControls />}
      {playlist.windows.length === 0 && <p className="editor-muted">Set a time window, or select this playlist as the default.</p>}
      {playlist.windows.map((window, index) => {
        const selectedDays = window.days ?? days
        function update(values: Partial<Window>) {
          change(playlist => ({ ...playlist, windows: playlist.windows.map(entry => entry.key === window.key ? { ...entry, ...values } : entry) }))
        }
        return (
          <div className="editor-row" key={window.key}>
            <Disclosure initialOpen={window.key === newKey} summary={`${window.days?.join(', ') || 'Every day'} · ${window.start || '?'}–${window.end || '?'}`}>
            <div className="editor-grid">
              <label>Start time<input type="time" required value={window.start} onChange={event => update({ start: event.target.value })} /></label>
              <label>End time<input type="time" required value={window.end} onChange={event => update({ end: event.target.value })} /></label>
            </div>
            <div className="editor-days" aria-label={`Days for window ${index + 1}`} role="group">
              {days.map(day => <button key={day} className="day" type="button" aria-pressed={selectedDays.includes(day)} onClick={() => {
                const next = days.filter(value => value === day ? !selectedDays.includes(value) : selectedDays.includes(value))
                update({ days: next.length === days.length ? undefined : next })
              }}>{day}</button>)}
            </div>
            </Disclosure>
            <div className="editor-row-actions">
              <button type="button" className="text-button remove" aria-label={`Remove window ${index + 1}`} onClick={() => change(playlist => ({ ...playlist, windows: playlist.windows.filter(entry => entry.key !== window.key) }))}>Remove window</button>
            </div>
          </div>
        )
      })}
    </section>
  )
}
