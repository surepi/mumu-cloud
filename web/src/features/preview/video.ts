'use strict'

export function annexBCodec(config: Uint8Array) {
  for (let i = 0; i + 6 < config.length; i++) {
    if (config[i] !== 0 || config[i + 1] !== 0 || config[i + 2] !== 1) continue
    const nal = i + 3
    if ((config[nal] & 31) !== 7) continue
    const profile = Array.from(config.subarray(nal + 1, nal + 4), (b) =>
      b.toString(16).padStart(2, '0'),
    ).join('')
    return 'avc1.' + profile
  }
  return null
}

export function openLivePreview(
  path: string,
  canvas: HTMLCanvasElement,
  onFrame: () => void,
  onClose: (reason: string) => void,
) {
  const address = new URL(path, location.href)
  address.protocol = address.protocol === 'https:' ? 'wss:' : 'ws:'
  const socket = new WebSocket(address)
  socket.binaryType = 'arraybuffer'
  const drawing = canvas.getContext('2d')!
  let decoder: VideoDecoder | null = null
  let config: Uint8Array = new Uint8Array()
  let haveKey = false
  let stopped = false
  let failure = ''

  function resetDecoder() {
    if (decoder && decoder.state !== 'closed') decoder.close()
    decoder = null
    haveKey = false
  }

  function stop() {
    stopped = true
    resetDecoder()
    socket.close()
  }

  function configure(payload: Uint8Array) {
    resetDecoder()
    const codec = annexBCodec(payload)
    if (!codec) throw new Error('视频缺少 H.264 参数')
    config = payload
    const current = new VideoDecoder({
      output(frame) {
        try {
          if (stopped || decoder !== current) return
          if (canvas.width !== frame.displayWidth || canvas.height !== frame.displayHeight) {
            canvas.width = frame.displayWidth
            canvas.height = frame.displayHeight
          }
          drawing.drawImage(frame, 0, 0)
          onFrame()
        } finally {
          frame.close()
        }
      },
      error() {
        if (decoder === current && !stopped) {
          failure = '当前浏览器无法解码这路 H.264 视频'
          socket.close()
        }
      },
    })
    decoder = current
    decoder.configure({ codec, optimizeForLatency: true })
  }

  socket.onmessage = ({ data }) => {
    if (stopped || data.byteLength <= 12) return
    const header = new DataView(data)
    if (header.getUint32(8) !== data.byteLength - 12) return
    const flags = header.getUint8(0)
    const payload = new Uint8Array(data, 12)
    try {
      if (flags & 0x80) {
        configure(payload)
        return
      }
      const key = Boolean(flags & 0x40)
      if (!decoder || (!key && !haveKey)) return
      if (decoder.decodeQueueSize >= 64) {
        socket.close()
        return
      }
      let frame = payload
      if (key) {
        frame = new Uint8Array(config.length + payload.length)
        frame.set(config)
        frame.set(payload, config.length)
        haveKey = true
      }
      const timestamp = (header.getUint32(0) & 0x3fffffff) * 0x100000000 + header.getUint32(4)
      decoder.decode(new EncodedVideoChunk({ type: key ? 'key' : 'delta', timestamp, data: frame }))
    } catch {
      failure = '视频解码失败，请刷新预览'
      socket.close()
    }
  }
  socket.onclose = () => {
    resetDecoder()
    if (!stopped) onClose(failure)
  }
  return stop
}
