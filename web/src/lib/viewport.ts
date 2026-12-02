// A phone keyboard covers the page, and the browser slides the page up to show the
// input, so the header would go out of view. The app stays in the part that is seen.
export function keepInView() {
  const seen = window.visualViewport
  if (!seen) return
  const fit = () => {
    if (seen.scale > 1.01) return // pinched in: the person moves around the page
    const root = document.documentElement.style
    root.setProperty('--seen-height', `${seen.height}px`)
    root.setProperty('--seen-top', `${seen.offsetTop}px`)
  }
  seen.addEventListener('resize', fit)
  seen.addEventListener('scroll', fit)
  fit()
}
