// Librarr fork theme "aurore": neutral graphite, violet accent, rose secondary.
// Component classes keep their Tailwind names (slate-*, indigo-*, purple-*);
// only the scales behind them change here. The ambience (halo background,
// glass header, gradient primary buttons, raised cards) lives in app.css.
// Contrasts (WCAG, scripted): slate-100/950 16.3, slate-400/800 5.6,
// white/indigo-600 5.7, white/purple-600 4.8, indigo-400/slate-900 5.8.
tailwind.config = {
  darkMode: 'class',
  theme: {
    extend: {
      fontFamily: { sans: ['Inter', 'system-ui', 'sans-serif'] },
      colors: {
        slate: {
          50: '#fafafb', 100: '#f1f0f4', 200: '#e0dfe6', 300: '#c7c5d0',
          400: '#a7a4b3', 500: '#82808e', 600: '#5e5c69', 700: '#43414d',
          800: '#2e2d36', 850: '#25242c', 900: '#1d1c23', 950: '#141318',
        },
        indigo: {
          50: '#f6f1ff', 100: '#ece2ff', 200: '#dac8ff', 300: '#c3a6ff',
          400: '#a881fb', 500: '#9061f3', 600: '#7646dc', 700: '#6136bf',
          800: '#4c2c96', 900: '#3a2474', 950: '#23154a',
        },
        purple: {
          400: '#f27fb8', 500: '#e85a9f', 600: '#c93a80', 700: '#a92d6a',
          800: '#872555', 900: '#661e42',
        },
      }
    }
  }
}
