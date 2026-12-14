export function point(
  box: Pick<DOMRect, 'width' | 'height' | 'left' | 'top'>,
  width: number,
  height: number,
  event: Pick<PointerEvent, 'clientX' | 'clientY'>,
  clamp = false,
) {
  const scale = Math.min(box.width / width, box.height / height)
  if (!scale || !width || !height) return null
  const x = Math.floor((event.clientX - box.left - (box.width - width * scale) / 2) / scale)
  const y = Math.floor((event.clientY - box.top - (box.height - height * scale) / 2) / scale)
  if (!clamp && (x < 0 || y < 0 || x >= width || y >= height)) return null
  return { width, height, x: Math.min(width - 1, Math.max(0, x)), y: Math.min(height - 1, Math.max(0, y)) }
}
