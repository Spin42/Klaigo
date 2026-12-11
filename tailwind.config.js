/** Tailwind builds internal/web/static/app.css from the templates and Go files. */
module.exports = {
  content: ["./internal/web/templates/*.html", "./internal/web/*.go"],
  darkMode: "media",
  theme: {
    extend: {
      fontFamily: { sans: ["system-ui", "-apple-system", "Segoe UI", "Roboto", "sans-serif"] },
      colors: {
        ok: "#0aac23",
        warn: "#fbb315",
        serious: "#f18a59",
        accent: { DEFAULT: "#2370cd", soft: "#cce3fd", dark: "#84b9f3" },
      },
      boxShadow: { card: "0 1px 2px rgba(11,11,11,0.04), 0 1px 1px rgba(11,11,11,0.03)" },
    },
  },
  plugins: [],
};
