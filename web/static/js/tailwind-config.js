// Librarr fork theme "prune de nuit": aubergine neutrals, a magenta-raspberry
// accent (hue kept away from the amber/red/green/blue status colours) and a
// lavender secondary. Component classes keep their Tailwind names (slate-*,
// indigo-*, purple-*); only the scales behind them change here.
// Contrasts (WCAG, scripted): slate-100/950 15.85, slate-400/850 6.00,
// white/indigo-600 5.51, white/purple-600 4.86, indigo-400/slate-900 6.27.
tailwind.config = {
  darkMode: 'class',
  theme: {
    extend: {
      fontFamily: { sans: ['Inter', 'system-ui', 'sans-serif'] },
      colors: {
        slate: {
          50: '#f8f6f9', 100: '#eeeaf1', 200: '#ddd6e2', 300: '#c6bccd',
          400: '#a497ad', 500: '#7e7288', 600: '#5a4e63', 700: '#3f3547',
          800: '#2c2432', 850: '#231c28', 900: '#1c1620', 950: '#141016',
        },
        indigo: {
          50: '#fcf0f6', 100: '#faddec', 200: '#f5c0dc', 300: '#f2a4ce',
          400: '#e771b6', 500: '#d74ca2', 600: '#b83087', 700: '#982470',
          800: '#791f58', 900: '#5d1a44', 950: '#380c27',
        },
        purple: {
          400: '#b9a4f5', 500: '#9b80ec', 600: '#7a5dd2', 700: '#6a4fbd',
          800: '#553f97', 900: '#3f2f70',
        },
      }
    }
  }
}
