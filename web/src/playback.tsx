import { useState } from 'react'

type PlaybackBoard = { id?: string; name: string }
export type PlaybackStatus = {
  revision: number
  mode: 'automatic' | 'playlist' | 'pin'
  selectedBoard?: number
  selectedPlaylist?: string
  until?: string
  source: 'waiting' | 'asleep' | 'idle' | 'playlist' | 'override' | 'pin' | 'alert'
  activePlaylist?: string
  currentVisit?: number
  jumpPending: boolean
  notice?: string
  boards: PlaybackBoard[] | null
  playlists: { id: string; eligible: boolean }[] | null
  visits: (PlaybackBoard & { eligible: boolean })[] | null
}

export type PlaybackRequest = {
  mode: 'automatic' | 'playlist' | 'pin' | 'jump'
  revision: number
  playlist?: string
  board?: number
  visit?: number
  durationSeconds?: number
}

const durations = [5, 15, 30, 60]
const boardLabel = ({ id, name }: PlaybackBoard) => id || name

function Duration({ label, value, setValue, indefinite }: {
  label: string; value: string; setValue: (value: string) => void; indefinite?: boolean
}) {
  return <label>{label}
    <select value={value} onChange={event => setValue(event.target.value)}>
      {indefinite && <option value="0">Until resumed</option>}
      {durations.map(minutes => <option key={minutes} value={minutes * 60}>{minutes} minutes</option>)}
    </select>
  </label>
}

export function PlaybackControls({ view, disabled, awake, error, formatTime, send }: {
  view: PlaybackStatus; disabled: boolean; awake: boolean; error: string
  formatTime: (date: string) => string; send: (request: PlaybackRequest) => Promise<void>
}) {
  const [playlist, setPlaylist] = useState('')
  const [playlistDuration, setPlaylistDuration] = useState('1800')
  const [pinDuration, setPinDuration] = useState('900')
  const [board, setBoard] = useState<{ revision: number; index: string }>()
  const [jump, setJump] = useState<{ revision: number; playlist: string; index: string }>()
  const playlists = view.playlists ?? []
  const boards = view.boards ?? []
  const visits = view.visits ?? []
  const selected = view.selectedBoard === undefined ? undefined : boards[view.selectedBoard]
  const selectedPlaylist = playlists.find(option => option.id === playlist)
  const active = view.activePlaylist === undefined ? 'None' : view.activePlaylist || 'Fallback rotation'
  const boardValue = board?.revision === view.revision ? board.index : ''
  const jumpValue = jump?.revision === view.revision && jump.playlist === view.activePlaylist ? jump.index : ''
  const hasEligibleVisits = visits.some(visit => visit.eligible)
  const canJump = view.source === 'playlist' && view.mode !== 'pin' && view.activePlaylist !== undefined && hasEligibleVisits
  const locked = disabled || !awake || view.revision === 0
  const anyPlaylist = playlists.some(option => option.eligible)
  const finish = view.until ? ` until ${formatTime(view.until)}` : ' until resumed'
  const mode = view.mode === 'pin' && selected ? `Pin ${boardLabel(selected)}${finish}`
    : view.mode === 'playlist' ? `Play ${view.selectedPlaylist}${finish}` : 'Automatic'
  const current = view.source === 'alert' ? 'An alert is showing.'
    : view.source === 'override' ? 'A saved board override is showing.'
      : view.mode === 'playlist' && !playlists.find(option => option.id === view.selectedPlaylist)?.eligible
        ? 'Waiting for the selected playlist’s conditions.' : ''
  const request = (values: Omit<PlaybackRequest, 'revision'>) => void send({ ...values, revision: view.revision })

  return (
    <section className="panel editor playback-panel" aria-labelledby="playback-heading">
      <h2 id="playback-heading">Playback</h2>
      <dl className="details">
        <div><dt>Active playlist</dt><dd>{awake ? active : 'Display asleep'}</dd></div>
        <div><dt>Playback mode</dt><dd>{mode}</dd></div>
      </dl>
      <div aria-live="polite">
        {awake && current && <p className="detail-message">{current}</p>}
        {view.jumpPending && <p className="detail-message">Jump requested.</p>}
        {view.notice && <p className="detail-message">{view.notice}</p>}
        {error && <p className="detail-message" role="alert">{error}</p>}
      </div>

      {playlists.length > 0 && <form onSubmit={event => {
        event.preventDefault()
        if (selectedPlaylist?.eligible) request({ mode: 'playlist', playlist, durationSeconds: Number(playlistDuration) })
      }}>
        <fieldset disabled={locked || !anyPlaylist} className="playback-fields">
          <label>Playlist
            <select required value={selectedPlaylist?.id ?? ''} onChange={event => setPlaylist(event.target.value)}>
              <option value="">Choose a playlist</option>
              {playlists.map(option => <option value={option.id} key={option.id} disabled={!option.eligible}>
                {option.id}{option.eligible ? '' : ' (conditions unmet)'}
              </option>)}
            </select>
          </label>
          <Duration label="Playlist duration" value={playlistDuration} setValue={setPlaylistDuration} />
          <button className="secondary" disabled={!selectedPlaylist?.eligible}>Play playlist</button>
        </fieldset>
      </form>}

      {boards.length > 0 && <form onSubmit={event => {
        event.preventDefault()
        if (boardValue) request({ mode: 'pin', board: Number(boardValue), durationSeconds: Number(pinDuration) })
      }}>
        <fieldset disabled={locked} className="playback-fields">
          <label>Board to pin
            <select required value={boardValue} onChange={event => setBoard({ revision: view.revision, index: event.target.value })}>
              <option value="">Choose a board</option>
              {boards.map((option, index) => <option key={index} value={index}>{boardLabel(option)}</option>)}
            </select>
          </label>
          <Duration label="Pin duration" value={pinDuration} setValue={setPinDuration} indefinite />
          <button className="secondary" disabled={!boardValue}>Pin board</button>
        </fieldset>
      </form>}

      {visits.length > 0 && <form onSubmit={event => {
        event.preventDefault()
        if (jumpValue && canJump) request({ mode: 'jump', playlist: view.activePlaylist, visit: Number(jumpValue) })
      }}>
        <fieldset disabled={locked || !canJump} className="playback-fields">
          <label>Playlist visit
            <select required value={jumpValue} onChange={event => setJump({
              revision: view.revision, playlist: view.activePlaylist ?? '', index: event.target.value,
            })}>
              <option value="">Choose a visit</option>
              {visits.map((visit, index) => <option key={index} value={index} disabled={!visit.eligible}>
                {index + 1}. {boardLabel(visit)}{view.currentVisit === index ? ' (current)' : visit.eligible ? '' : ' (conditions unmet)'}
              </option>)}
            </select>
          </label>
          <button className="secondary" disabled={!jumpValue || !visits[Number(jumpValue)]?.eligible}>Jump to board</button>
        </fieldset>
      </form>}

      {view.mode !== 'automatic' && (
        <button type="button" className="secondary" disabled={disabled} onClick={() => request({ mode: 'automatic' })}>
          Resume automatic playback
        </button>
      )}
    </section>
  )
}
