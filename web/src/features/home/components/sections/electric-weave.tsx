/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { useEffect, useEffectEvent, useRef } from 'react'

// Each strand follows the same two curves. Varying the control points makes
// the threads fan out, cross at the waist and fold back into the logo.
function ribbonPath(index: number, strand: number) {
  const source = 100 + index * 200
  const side = index - 2
  if (!side) {
    return `M500 0 C${500 + strand * 56} 52 ${500 - strand * 36} 68 500 105 S${500 + strand * 24} 155 500 200`
  }
  const outer = Math.abs(side) === 2
  const waist = outer ? 106 : 81
  const fold = strand * (outer ? 40 : 29)
  return `M${source} 0 C${source + strand * 26} ${waist + fold} ${500 + side * 151} ${waist + fold} ${500 + side * 103} ${waist} S${500 + side * 23} ${waist + 20 - fold} 500 200`
}

const bundles = ['#305efe', '#009bda', '#7656ff', '#217cff', '#7551ee'].map(
  (color, index) => ({
    color,
    silk: Array.from({ length: 13 }, (_, i) => ribbonPath(index, (i - 6) / 6)),
  })
)

// Sample the actual SVG strands once. The current can then move between
// two sides of the weave without measuring paths during animation.
function sampleStrand(path: SVGPathElement) {
  const length = path.getTotalLength()
  return Array.from({ length: 121 }, (_, i) => {
    const point = path.getPointAtLength((length * i) / 120)
    return { x: point.x / 1000, y: point.y / 200 }
  })
}

// The current jumps across the local direction of the silk. Compute that
// direction in screen space so the arc bends with the weave on narrow screens.
function projectBundle(
  [a, b]: ReturnType<typeof sampleStrand>[],
  width: number,
  height: number
) {
  return a.map((point, i) => {
    const prev = a[Math.max(0, i - 1)]
    const next = a[Math.min(a.length - 1, i + 1)]
    const dx = (next.x - prev.x) * width
    const dy = (next.y - prev.y) * height
    const length = Math.hypot(dx, dy) || 1
    return {
      x: ((point.x + b[i].x) * width) / 2,
      y: ((point.y + b[i].y) * height) / 2,
      spreadX: ((b[i].x - point.x) * width) / 2,
      spreadY: ((b[i].y - point.y) * height) / 2,
      nx: -dy / length,
      ny: dx / length,
    }
  })
}

type Bundle = ReturnType<typeof projectBundle>

function discharge(
  ctx: CanvasRenderingContext2D,
  route: Bundle,
  color: string,
  progress: number,
  time: number,
  width: number
) {
  const count = route.length - 1
  const center = progress * count
  const radius = count * 0.21
  const start = Math.max(0, Math.floor(center - radius))
  const end = Math.min(count, Math.ceil(center + radius))
  if (end <= start + 1) return

  const trunk = new Path2D()
  const branches = new Path2D()
  const unit = Math.min(1, width / 700 + 0.23)
  const step = Math.abs(route[0].x - route[count].x) < 130 ? 3 : 2
  const first = Math.floor(start / step) * step
  for (let sample = first; sample < end + step; sample += step) {
    const i = Math.min(end, Math.max(start, sample))
    const { x, y, spreadX, spreadY, nx, ny } = route[i]
    const split = Math.sin((Math.PI * (i - start)) / (end - start))
    const mix = 0.52 * Math.cos(i * 0.095 + time * 0.16)
    const noise =
      Math.sin(i * 17.73 + time) + 0.55 * Math.sin(i * 5.7 - time * 1.4)
    const jitter = (i % 5 === 0 ? 2.5 : 1.3) * noise * split * unit
    const tx = x + spreadX * mix + nx * jitter
    const ty = y + spreadY * mix + ny * jitter
    trunk.lineTo(tx, ty)

    // Split towards a neighbouring conductor, then rejoin the main arc.
    const fork = mix + (0.62 - mix) * split
    const bx = x + spreadX * fork - nx * jitter * 0.85
    const by = y + spreadY * fork - ny * jitter * 0.85
    branches.lineTo(bx, by)
  }

  // A symmetric falloff lights a section of thread without a leading dot.
  const from = route[start]
  const to = route[end]
  const glow = ctx.createLinearGradient(from.x, from.y, to.x, to.y)
  glow.addColorStop(0, `${color}00`)
  glow.addColorStop(0.26, color)
  glow.addColorStop(0.74, color)
  glow.addColorStop(1, `${color}00`)
  ctx.strokeStyle = glow
  ctx.shadowColor = color
  ctx.shadowBlur = (6 * ctx.canvas.width) / width
  ctx.lineWidth = 3.2 * unit
  ctx.stroke(trunk)
  ctx.lineWidth = 1.05 * unit
  ctx.stroke(branches)
  ctx.shadowBlur = 0
  const core = ctx.createLinearGradient(from.x, from.y, to.x, to.y)
  core.addColorStop(0, '#8feaff00')
  core.addColorStop(0.32, '#dffaff')
  core.addColorStop(0.68, '#dffaff')
  core.addColorStop(1, '#8feaff00')
  ctx.strokeStyle = core
  ctx.lineWidth = 1.2 * unit
  ctx.stroke(trunk)
}

export function ElectricWeave({ active }: { active: number | null }) {
  const ref = useRef<HTMLDivElement>(null)
  const selection = useEffectEvent(() => active)
  useEffect(() => {
    const root = ref.current
    if (
      !root ||
      typeof ResizeObserver === 'undefined' ||
      typeof IntersectionObserver === 'undefined' ||
      typeof Path2D === 'undefined'
    ) {
      return
    }
    const canvas = root.querySelector('canvas')
    const ctx = canvas?.getContext('2d')
    if (!canvas || !ctx) return
    const strands = Array.from(root.querySelectorAll('g'), (group) =>
      Array.from(
        group.querySelectorAll<SVGPathElement>('[data-conductor]'),
        sampleStrand
      )
    )
    let routes: Bundle[] = []
    let width = 0
    let height = 0
    let frame = 0
    let visible = false
    let focused: number | null = null
    let focusStart = 0
    const reduced = window.matchMedia('(prefers-reduced-motion: reduce)')
    const draw = (now: number) => {
      ctx.clearRect(0, 0, width, height)
      const selected = selection()
      if (focused !== selected) {
        focusStart = now
        focused = selected
      }
      routes.forEach((route, index) => {
        const highlighted = selected === index
        if (selected !== null && !highlighted) return
        const phase = highlighted
          ? ((now - focusStart + 320) / 2100) % 1
          : (now / 4500 + (2 * index) / routes.length) % 1
        const progress = phase * (highlighted ? 1.94 : 3.63) - 0.21
        ctx.globalAlpha = Math.max(
          0,
          Math.min(1, (progress + 0.14) * 5, (1.14 - progress) * 5)
        )
        if (!ctx.globalAlpha) return
        ctx.globalAlpha *= highlighted ? 0.9 : 0.72
        discharge(
          ctx,
          route,
          bundles[index].color,
          progress,
          now * 0.005 + index,
          width
        )
      })
      frame = requestAnimationFrame(draw)
    }
    const sync = () => {
      cancelAnimationFrame(frame)
      ctx.clearRect(0, 0, width, height)
      if (visible && !reduced.matches && width && height) {
        frame = requestAnimationFrame(draw)
      }
    }
    const size = new ResizeObserver(([entry]) => {
      width = entry.contentRect.width
      height = entry.contentRect.height
      routes = strands.map((pair) => projectBundle(pair, width, height))
      const density = Math.min(window.devicePixelRatio, 2)
      canvas.width = Math.round(width * density)
      canvas.height = Math.round(height * density)
      ctx.setTransform(density, 0, 0, density, 0, 0)
      ctx.lineJoin = 'round'
      sync()
    })
    const view = new IntersectionObserver(([entry]) => {
      visible = entry.isIntersecting
      sync()
    })
    size.observe(root)
    view.observe(root)
    reduced.addEventListener('change', sync)
    return () => {
      size.disconnect()
      view.disconnect()
      reduced.removeEventListener('change', sync)
      cancelAnimationFrame(frame)
    }
  }, [])

  return (
    <div ref={ref} className='starlace-weave' aria-hidden='true'>
      <svg viewBox='0 0 1000 200' preserveAspectRatio='none' fill='none'>
        {bundles.map(({ color, silk }, index) => (
          <g key={color} style={{ color }} data-active={active === index}>
            <path d={silk[6]} className='starlace-haze' />
            {silk.map((path, i) => (
              <path
                key={path}
                d={path}
                data-conductor={i === 2 || i === 10 ? '' : undefined}
                stroke={i === 3 || i === 11 ? 'var(--gold)' : 'currentColor'}
                opacity={i === 3 || i === 6 ? 0.88 : 0.19 + (i % 4) * 0.085}
              />
            ))}
          </g>
        ))}
      </svg>
      <canvas />
    </div>
  )
}
