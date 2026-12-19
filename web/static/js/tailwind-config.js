// Librarr fork theme "Reliure" (audits/refonte-ui-2026-12.md, palette in
// audits/palette-reliure.md): neutral near-black, one teal accent ("Lagon").
// Component classes keep their Tailwind names: slate-* = neutrals, indigo-* =
// the accent (indigo-600 stays dark enough for the white text still hard-coded
// on buttons: 4.72), purple-* = a neutral secondary. Green (emerald) and blue
// (sky) statuses are folded into the neutrals: next to the teal accent a green
// read as the accent (ΔE 0.05). Contrasts verified by script.
tailwind.config = {
  darkMode: 'class',
  theme: {
    extend: {
      fontFamily: { sans: ['Inter', 'system-ui', 'sans-serif'] },
      colors: {
        slate: {
          50: '#F8F8F9', 100: '#F1F1F2', 200: '#DCDDE0', 300: '#BEC0C5',
          400: '#A4A7AE', 500: '#8C9097', 600: '#4D5058', 700: '#2E3137',
          800: '#26282D', 850: '#1C1E22', 900: '#141518', 950: '#0B0C0E',
        },
        indigo: {
          50: '#E6FDF7', 100: '#CBFAF0', 200: '#9AF4E2', 300: '#5AE5CE',
          400: '#1EC8B0', 500: '#12AB96', 600: '#0A8272', 700: '#0F6D5F',
          800: '#0C5349', 900: '#093C34', 950: '#052721',
        },
        purple: {
          400: '#A4A7AE', 500: '#8C9097', 600: '#4D5058', 700: '#3A3D44',
          800: '#2E3137', 900: '#26282D',
        },
        violet: {
          300: '#BEC0C5', 400: '#A4A7AE', 500: '#8C9097',
        },
        emerald: {
          200: '#F1F1F2', 300: '#DCDDE0', 400: '#DCDDE0', 500: '#A4A7AE',
          600: '#4D5058', 700: '#2E3137', 800: '#26282D', 900: '#1C1E22',
        },
        sky: {
          200: '#F1F1F2', 300: '#DCDDE0', 400: '#BEC0C5', 500: '#A4A7AE',
          600: '#4D5058', 700: '#2E3137', 800: '#26282D', 900: '#1C1E22',
        },
        red: {
          300: '#F79A96', 400: '#F35E59',
        },
      }
    }
  }
}
