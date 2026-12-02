// A moment after something worked: a button says Saved for 2 seconds.
export function flash(ms = 2000) {
  let on = $state(false)
  let timer: ReturnType<typeof setTimeout>
  return {
    get on() {
      return on
    },
    fire() {
      on = true
      clearTimeout(timer)
      timer = setTimeout(() => (on = false), ms)
    },
  }
}
