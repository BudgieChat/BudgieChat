// One confirm dialog for the whole app; ConfirmDialog in App shows it.
interface Question {
  title: string
  body: string
  confirm: string
  cancel: string
  calm: boolean // nothing is lost: the confirm button is blue, not red
  answer: (ok: boolean) => void
}

export const question = $state<{ current: Question | null }>({ current: null })

// ask resolves true when the person picks the confirm button, false otherwise.
export function ask(
  title: string,
  body: string,
  confirm: string,
  { cancel = 'Cancel', calm = false } = {},
): Promise<boolean> {
  question.current?.answer(false)
  return new Promise((answer) => {
    question.current = { title, body, confirm, cancel, calm, answer }
  })
}
