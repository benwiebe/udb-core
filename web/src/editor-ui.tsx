import { useEffect } from 'react'
import type { FormEvent, ReactNode } from 'react'

export function useUnsavedChangesWarning(dirty: boolean) {
  useEffect(() => {
    if (!dirty) return
    const beforeUnload = (event: BeforeUnloadEvent) => { event.preventDefault(); event.returnValue = '' }
    window.addEventListener('beforeunload', beforeUnload)
    return () => window.removeEventListener('beforeunload', beforeUnload)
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
