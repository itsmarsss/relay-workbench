// A draft lives only in this document. The dock and the full chat can mount independently,
// and a request can finish after the panel that started it has gone away.
type Text = { draft: string; editing: string; original: string };
const empty: Text = { draft: '', editing: '', original: '' };
const drafts = new Map<string, ChatDraft>();
const key = (task: string, id: string) => JSON.stringify([task, id]);

export function chatDraft(task: string, id: string) {
  const name = key(task, id);
  let value = drafts.get(name);
  if (!value) {
    value = new ChatDraft();
    drafts.set(name, value);
  }
  return value;
}

export function forgetChatDraft(task: string, id: string) {
  drafts.delete(key(task, id));
}

// The first send creates a conversation. Keep the same object so edits, uploads and
// late responses still reach its composer after the server assigns an ID.
export function assignChatDraft(task: string, id: string, draft: ChatDraft) {
  drafts.set(key(task, id), draft);
  if (drafts.get(key(task, '')) === draft) forgetChatDraft(task, '');
}

class ChatDraft {
  private listeners = new Set<() => void>();
  private state = { text: empty, sending: false, error: '' };
  subscribe = (notify: () => void) => {
    this.listeners.add(notify);
    return () => this.listeners.delete(notify);
  };
  read = () => this.state;
  private update(changes: Partial<typeof this.state>) {
    this.state = { ...this.state, ...changes };
    this.listeners.forEach((notify) => notify());
  }
  change(value: string | ((draft: string) => string)) {
    const { text } = this.state;
    const draft = typeof value === 'string' ? value : value(text.draft);
    this.update({ text: { ...text, draft } });
  }
  edit(editing: string, draft: string) {
    const { text } = this.state;
    this.update({ text: { editing, draft, original: text.editing ? text.original : text.draft } });
  }
  cancelEdit() {
    this.update({ text: { ...empty, draft: this.state.text.original }, error: '' });
  }
  start(text: Text) {
    if (this.state.sending || this.state.text !== text) return false;
    this.update({ sending: true, error: '' });
    return true;
  }
  finish(sent: Text, error = '') {
    // Object identity distinguishes the submitted version even if the user typed it again.
    const { text } = this.state;
    this.update({
      sending: false,
      error,
      text: error || text !== sent ? text : { ...empty, draft: sent.original },
    });
  }
}
