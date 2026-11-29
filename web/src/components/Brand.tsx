// A small gradient mark in the spirit of Cursor's cube: restrained brand
// color, dark interior, no external image asset.
export function BrandMark({ size = 24, className = '' }: { size?: number; className?: string }) {
  const radius = Math.max(5, Math.round(size * 0.27))
  return (
    <span
      className={`relative inline-flex shrink-0 items-center justify-center overflow-hidden ${className}`}
      style={{
        width: size,
        height: size,
        borderRadius: radius,
        background:
          'conic-gradient(from 220deg at 50% 50%, #67e8f9, #818cf8 38%, #f0abfc 68%, #67e8f9)',
      }}
      aria-hidden="true"
    >
      <span
        className="absolute inset-[1.5px] flex items-center justify-center bg-ink-900"
        style={{ borderRadius: radius - 1 }}
      >
        <span
          className="font-semibold leading-none text-[#e8e8e8]"
          style={{ fontSize: size * 0.44, letterSpacing: '-0.04em' }}
        >
          d
        </span>
      </span>
    </span>
  )
}
