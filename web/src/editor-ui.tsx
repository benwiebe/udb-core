import { useEffect } from 'react'
import type { FormEvent, ReactNode } from 'react'

export function useDraftGuard(dirty: boolean) {
  useEffect(() => {
    if (!dirty) return
    const beforeUnload = (event: BeforeUnloadEvent) => { event.preventDefault(); event.returnValue = '' }
    let approvedHash = ''
    const navigate = (event: MouseEvent) => {
      const link = (event.target as Element).closest('a[href]') as HTMLAnchorElement | null
      if (!link || event.defaultPrevented || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return
      if (link.href === location.href) return
      if (!window.confirm('Discard unsaved changes?')) event.preventDefault()
      else if (link.origin === location.origin && link.pathname === location.pathname && link.search === location.search) approvedHash = link.hash
    }
    let previousHash = window.location.hash
    const hashChange = () => {
      const next = window.location.hash
      if (next === previousHash) return
      if (next === approvedHash) { approvedHash = ''; previousHash = next; return }
      if (!window.confirm('Discard unsaved changes?')) {
        history.replaceState(null, '', previousHash || '#now')
        window.dispatchEvent(new HashChangeEvent('hashchange'))
      } else previousHash = next
    }
    window.addEventListener('hashchange', hashChange)
    window.addEventListener('beforeunload', beforeUnload)
    document.addEventListener('click', navigate)
    return () => { window.removeEventListener('hashchange', hashChange); window.removeEventListener('beforeunload', beforeUnload); document.removeEventListener('click', navigate) }
  }, [dirty])
}

const validatingForms = new WeakSet<HTMLFormElement>()

export function revealInvalid(event: FormEvent<HTMLFormElement>, selectSection?: (section: string) => void, showError?: (message: string) => void) {
  event.preventDefault()
  const form = event.currentTarget
  if (validatingForms.has(form)) return
  validatingForms.add(form)
  requestAnimationFrame(() => validatingForms.delete(form))
  const target = event.target as HTMLElement
  const section = target.closest<HTMLElement>('[data-editor-section]')?.dataset.editorSection
  if (section) selectSection?.(section)
  let parent = target.parentElement
  while (parent) {
    if (parent instanceof HTMLDetailsElement) parent.open = true
    parent = parent.parentElement
  }
  showError?.((target as HTMLInputElement).validationMessage || 'Please check this field.')
  requestAnimationFrame(() => target.focus())
}

export function ExpandControls() {
  function setOpen(event: React.MouseEvent<HTMLButtonElement>, open: boolean) {
    const list = event.currentTarget.closest('[data-disclosure-list]')
    list?.querySelectorAll<HTMLDetailsElement>('details.editor-disclosure').forEach(details => { details.open = open })
  }
  return <div className="disclosure-controls"><button type="button" className="text-button" onClick={event => setOpen(event, true)}>Expand all</button><button type="button" className="text-button" onClick={event => setOpen(event, false)}>Collapse all</button></div>
}

export function Disclosure({ summary, children, initialOpen = false }: { summary: ReactNode; children: ReactNode; initialOpen?: boolean }) {
  return <details className="editor-disclosure" open={initialOpen || undefined}><summary>{summary}</summary><div className="disclosure-body">{children}</div></details>
}
