/** @type {import('tailwindcss').Config} */
export default {
  content: ['./index.html', './src/**/*.{ts,tsx}'],
  theme: {
    extend: {
      // The values are in src/index.css, once for light and once for dark.
      colors: {
        page: 'var(--page)',
        surface: 'var(--surface)',
        ink: 'var(--ink)',
        quiet: 'var(--quiet)',
        line: 'var(--line)',
        accent: 'var(--series-1)',
        good: 'var(--good)',
        warning: 'var(--warning)',
        critical: 'var(--critical)',
      },
    },
  },
  plugins: [],
}
