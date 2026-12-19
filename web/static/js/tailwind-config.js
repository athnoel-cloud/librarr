// Librarr fork theme "encre et ambre": warm graphite neutrals and an amber
// accent. The component classes keep their Tailwind names (slate-*, indigo-*,
// purple-*); only the scales behind them change here, so the whole UI follows.
// Contrasts (WCAG): slate-100/950 15.9, slate-400/900 6.9, white/indigo-600 5.1,
// indigo-300/slate-900 10.1.
tailwind.config = {
  darkMode: 'class',
  theme: {
    extend: {
      fontFamily: { sans: ['Inter', 'system-ui', 'sans-serif'] },
      colors: {
        slate: {
          50: '#f7f6f3', 100: '#eeece7', 200: '#dcd9d1', 300: '#c4bfb5',
          400: '#a8a397', 500: '#878276', 600: '#615d55', 700: '#46433d',
          800: '#2e2c28', 850: '#252320', 900: '#1c1b18', 950: '#131210',
        },
        indigo: {
          50: '#fff8eb', 100: '#fdecc8', 200: '#fbd68c', 300: '#f7bd55',
          400: '#efa32e', 500: '#d98a14', 600: '#a15d08', 700: '#8f520b',
          800: '#74410f', 900: '#5f3610', 950: '#361b05',
        },
        purple: {
          400: '#d97a55', 500: '#c25a38', 600: '#a8452a', 700: '#8a3a24',
          800: '#6f2f1e', 900: '#55251a',
        },
      }
    }
  }
}
