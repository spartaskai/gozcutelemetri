/** A row of buttons of which exactly one is chosen. */
export function Segments<T extends string>({ label, options, value, onChange }: {
  label: string
  options: { value: T; text: string }[]
  value: T
  onChange: (value: T) => void
}) {
  return (
    <div role="group" aria-label={label} className="flex rounded-md border border-line bg-surface p-0.5">
      {options.map((o) => (
        <button
          key={o.value}
          type="button"
          aria-pressed={o.value === value}
          className={`h-8 rounded px-3 text-sm ${o.value === value ? 'bg-ink font-medium text-surface' : 'text-quiet hover:text-ink'}`}
          onClick={() => onChange(o.value)}
        >
          {o.text}
        </button>
      ))}
    </div>
  )
}
