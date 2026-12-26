import { useEffect, useRef, useState } from 'react'
import { createRoot } from 'react-dom/client'
import { BoardsEditor } from './boards'
import { PlaybackControls } from './playback'
import type { PlaybackRequest, PlaybackStatus } from './playback'
import { PlaylistEditor } from './playlists'
import './style.css'

type DisplayStatus = {
  displayOff: boolean
  desiredOff: boolean
  scheduledOff: boolean
  transitionFailed: boolean
  board?: string
  overrideUntil?: string
  nextTransition?: string
  playback?: PlaybackStatus
  runtime?: { datasources: { id: string; state: string; reason?: string }[]; boards: { id?: string; plugin: string; boardId: string; kind: string; state: string; reason?: string; failures?: number }[] }
}

type Mode = 'wake' | 'sleep' | 'schedule'

const clock = new Intl.DateTimeFormat(undefined, { hour: 'numeric', minute: '2-digit' })
const dayClock = new Intl.DateTimeFormat(undefined, { weekday: 'short', hour: 'numeric', minute: '2-digit' })

function formatTime(value: string) {
  const date = new Date(value)
  return (date.toDateString() === new Date().toDateString() ? clock : dayClock).format(date)
}

async function readResponse(response: Response): Promise<DisplayStatus> {
  if (!response.ok) {
    const body = await response.json().catch(() => null)
    throw new Error(body?.error ?? 'The Pi could not complete the request.')
  }
  return response.json()
}

function PowerGlyph({ off }: { off: boolean }) {
  return <span aria-hidden="true" className={`power-glyph${off ? ' power-glyph--off' : ''}`} />
}

function App() {
  const [navigation, setNavigation] = useState(() => {
    const page = window.location.hash
    return { page, visitedBoards: page === '#boards', visitedPlaylists: page === '#playlists' }
  })
  const { page, visitedBoards, visitedPlaylists } = navigation
  const playlistPage = page === '#playlists'
  const boardsPage = page === '#boards'
  const [status, setStatus] = useState<DisplayStatus>()
  const [connected, setConnected] = useState<boolean>()
  const [saving, setSaving] = useState<'power' | 'playback'>()
  const [error, setError] = useState<{ area: 'power' | 'playback'; message: string }>()
  const activeWrite = useRef(false)
  const generation = useRef(0)

  useEffect(() => {
    const navigate = () => {
      const page = window.location.hash
      setNavigation(previous => ({
        page,
        visitedBoards: previous.visitedBoards || page === '#boards',
        visitedPlaylists: previous.visitedPlaylists || page === '#playlists',
      }))
    }
    window.addEventListener('hashchange', navigate)
    return () => window.removeEventListener('hashchange', navigate)
  }, [])

  useEffect(() => {
    let stopped = false
    let timer: number
    const abort = new AbortController()

    async function poll() {
      const request = generation.current
      if (!activeWrite.current) {
        try {
          const signal = AbortSignal.any([abort.signal, AbortSignal.timeout(5000)])
          const status = await readResponse(await fetch('/api/status', { signal }))
          if (!stopped && request === generation.current) {
            setStatus(status)
            setConnected(true)
          }
        } catch {
          if (!stopped && request === generation.current) setConnected(false)
        }
      }
      if (!stopped) timer = window.setTimeout(poll, 1500)
    }

    void poll()
    return () => {
      stopped = true
      window.clearTimeout(timer)
      abort.abort()
    }
  }, [])

  async function changeDisplay(area: 'power' | 'playback', body: { mode: Mode } | PlaybackRequest) {
    if (activeWrite.current) return
    activeWrite.current = true
    generation.current++
    setSaving(area)
    setError(undefined)
    try {
      const response = await fetch(area === 'power' ? '/api/power/override' : '/api/playback', {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body),
        signal: AbortSignal.timeout(5000),
      })
      setStatus(await readResponse(response))
      setConnected(true)
    } catch (error) {
      setError({ area, message: error instanceof Error ? error.message : 'Could not change the display state.' })
    } finally {
      activeWrite.current = false
      setSaving(undefined)
    }
  }

  const pending = status && status.displayOff !== status.desiredOff
  const transition = status?.desiredOff ? 'Turning off…' : 'Waking…'
  const title = !status ? 'Checking display…' : status.displayOff ? 'Display asleep' : 'Display on'
  const next = status?.nextTransition ? `${status.scheduledOff ? 'Wakes' : 'Sleeps'} at ${formatTime(status.nextTransition)}` : 'No upcoming change'
  const override = status?.overrideUntil ? `Override until ${formatTime(status.overrideUntil)}` : 'Following schedule'

  return (
    <main className="page">
      <header className="masthead">
        <div className="brand"><span className="matrix-mark" aria-hidden="true" />Universal Display Board</div>
        <span className={`connection${connected ? ' connection--online' : ''}`} role="status">
          {connected === undefined ? 'Connecting' : connected ? 'Connected' : 'Disconnected'}
        </span>
      </header>
      <nav className="page-nav" aria-label="Main navigation">
        <a href="#now" aria-current={!playlistPage && !boardsPage ? 'page' : undefined}>Now</a>
        <a href="#playlists" aria-current={playlistPage ? 'page' : undefined}>Playlists</a>
        <a href="#boards" aria-current={boardsPage ? 'page' : undefined}>Boards</a>
      </nav>

      {visitedBoards && <div hidden={!boardsPage}><BoardsEditor active={boardsPage} /></div>}
      {visitedPlaylists && <div hidden={!playlistPage}><PlaylistEditor active={playlistPage} /></div>}
      {!boardsPage && !playlistPage && <section aria-labelledby="heading" className="controls">
        <h1 id="heading">Display control</h1>
        <div className="panel">
          <div className="panel-status">
            <PowerGlyph off={status?.displayOff ?? true} />
            <div aria-live="polite">
              <h2>{title}</h2>
              {pending && <p>{status.transitionFailed ? 'The display did not respond. Retrying…' : transition}</p>}
              {!pending && status?.board && !status.displayOff && <p>Showing <strong>{status.board}</strong></p>}
            </div>
          </div>

          {status && (
            <>
              <dl className="details">
                <div><dt>Schedule</dt><dd>{next}</dd></div>
                <div><dt>Power mode</dt><dd>{override}</dd></div>
              </dl>
              <div className="actions">
                <button className="primary" disabled={!connected || !!saving || pending} onClick={() => void changeDisplay('power', { mode: status.displayOff ? 'wake' : 'sleep' })}>
                  {saving === 'power' ? 'Sending…' : status.displayOff ? 'Wake now' : 'Off now'}
                </button>
                {status.overrideUntil && (
                  <button className="secondary" disabled={!connected || !!saving} onClick={() => void changeDisplay('power', { mode: 'schedule' })}>
                    Resume schedule
                  </button>
                )}
              </div>
            </>
          )}
          {connected === false && <p className="detail-message" role="status">Trying to reconnect to UDB…</p>}
          {error?.area === 'power' && <p className="detail-message" role="alert">{error.message}</p>}
        </div>
        {status?.runtime && <section className="panel" aria-labelledby="runtime-status">
          <h2 id="runtime-status">Startup and board status</h2>
          <p>Datasource readiness reports the initial snapshot, not ongoing connection health.</p>
          {status.runtime.datasources.length > 0 && <><h3>Datasources</h3><ul>
            {status.runtime.datasources.map((source, index) => <li key={`${source.id}-${index}`}><strong>{source.id || 'Unnamed datasource'}</strong>: {source.state}{source.reason && ` — ${source.reason}`}</li>)}
          </ul></>}
          {status.runtime.boards.length > 0 && <><h3>Boards</h3><ul>
            {status.runtime.boards.map((board, index) => <li key={`${board.kind}-${board.plugin}-${board.boardId}-${index}`}><strong>{board.id || `${board.plugin}/${board.boardId}`}</strong> ({board.kind}): {board.state}{board.failures ? ` · ${board.failures} consecutive failures` : ''}{board.reason && ` — ${board.reason}`}</li>)}
          </ul></>}
        </section>}
        {status?.playback && <PlaybackControls view={status.playback} awake={!status.displayOff && !status.desiredOff}
          disabled={!connected || !!saving} error={error?.area === 'playback' ? error.message : ''}
          formatTime={formatTime} send={request => changeDisplay('playback', request)} />}
      </section>}
    </main>
  )
}

createRoot(document.getElementById('root')!).render(<App />)
