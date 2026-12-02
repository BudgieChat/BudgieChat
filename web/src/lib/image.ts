// The server does not resize images; clients send them small.

function draw(img: ImageBitmap, scale: number, type: string, quality: number): Promise<Blob> {
  const canvas = document.createElement('canvas')
  canvas.width = Math.max(1, Math.round(img.width * scale))
  canvas.height = Math.max(1, Math.round(img.height * scale))
  const ctx = canvas.getContext('2d')!
  if (type === 'image/jpeg') {
    // jpeg has no transparency; make it white instead of black
    ctx.fillStyle = '#fff'
    ctx.fillRect(0, 0, canvas.width, canvas.height)
  }
  ctx.drawImage(img, 0, 0, canvas.width, canvas.height)
  return new Promise((resolve, reject) =>
    canvas.toBlob(
      (b) => (b ? resolve(b) : reject(new Error('cannot encode image'))),
      type,
      quality,
    ),
  )
}

// shrinkImage makes a photo at most maxPx on its long side (upload.image_max_px).
// GIFs and other files come back as they are, and so does anything that fails.
export async function shrinkImage(file: File, maxPx: number): Promise<File> {
  if (!['image/jpeg', 'image/png', 'image/webp'].includes(file.type)) return file
  try {
    const img = await createImageBitmap(file)
    const scale = maxPx / Math.max(img.width, img.height)
    if (scale >= 1) return file
    const type = file.type === 'image/png' ? 'image/png' : 'image/jpeg'
    const blob = await draw(img, scale, type, 0.85)
    const name = type === 'image/png' ? file.name : file.name.replace(/\.\w+$/, '') + '.jpg'
    return new File([blob], name, { type })
  } catch {
    return file
  }
}

// avatarImage makes a JPEG of at most maxPx a side and maxKb, as the server asks.
export async function avatarImage(file: File, maxPx: number, maxKb: number): Promise<Blob> {
  const img = await createImageBitmap(file)
  let scale = Math.min(1, maxPx / Math.max(img.width, img.height))
  for (;;) {
    for (const quality of [0.9, 0.8, 0.7, 0.6]) {
      const blob = await draw(img, scale, 'image/jpeg', quality)
      if (blob.size <= maxKb * 1024) return blob
    }
    scale /= 2
  }
}
