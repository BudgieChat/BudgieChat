// One report dialog for the whole app; ReportDialog in App shows it.
export interface Subject {
  user_id: string
  message_id?: string // missing: about the person
  sealed?: string // the text of an encrypted message, which goes with the report
}

export const reporting = $state<{ current: Subject | null }>({ current: null })

export const REASONS = [
  ['spam', 'Spam'],
  ['harassment', 'Harassment or hate'],
  ['violence_sexual', 'Violence or sexual content'],
  ['other', 'Something else'],
] as const
