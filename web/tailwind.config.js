/** @type {import('tailwindcss').Config} */
export default {
  content: ['./index.html', './src/**/*.{ts,tsx}'],
  theme: {
    extend: {
      colors: {
        // Neutral graphite ramp modeled on Cursor's dark editor: no blue
        // tint in the surfaces, a single restrained blue for focus only.
        ink: {
          950: '#141414',
          900: '#181818',
          850: '#1f1f1f',
          800: '#232323',
          750: '#292929',
          700: '#303030',
          600: '#3a3a3a',
          500: '#4a4a4a',
        },
        line: '#2b2b2b',
        brand: {
          400: '#8ab4ff',
          500: '#6a9bff',
          600: '#4d8dff',
        },
      },
      fontFamily: {
        sans: [
          '-apple-system',
          'BlinkMacSystemFont',
          '"Segoe UI"',
          '"PingFang SC"',
          '"Microsoft YaHei"',
          'Inter',
          'Roboto',
          'sans-serif',
        ],
        mono: ['"SF Mono"', 'Menlo', 'Consolas', '"Liberation Mono"', 'monospace'],
      },
    },
  },
  plugins: [],
}
