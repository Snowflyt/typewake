export default {
  parserPreset: {
    parserOpts: {
      headerPattern: /^(\S+) ([a-z]+)(?:\(([^)]+)\))?!?: (.+)$/,
      headerCorrespondence: ["emoji", "type", "scope", "subject"],
    },
  },
  plugins: [
    {
      rules: {
        "commit-emoji": ({ emoji }) => [
          ["🎉", "✨", "🐞", "📃", "🌈", "🦄", "🎈", "🧪", "🔧", "🐎", "🐳", "↩"].includes(emoji),
          'Use a commit emoji, for example "✨ feat: Add type tracing".',
        ],
      },
    },
  ],
  rules: {
    "commit-emoji": [2, "always"],
    "body-leading-blank": [2, "always"],
    "footer-leading-blank": [2, "always"],
    "header-max-length": [2, "always", 72],
    "scope-case": [2, "always", ["lower-case", "upper-case"]],
    "subject-case": [2, "always", "sentence-case"],
    "subject-empty": [2, "never"],
    "subject-full-stop": [2, "never", "."],
    "subject-exclamation-mark": [2, "never"],
    "type-enum": [
      2,
      "always",
      [
        "init",
        "feat",
        "fix",
        "docs",
        "style",
        "refactor",
        "perf",
        "test",
        "build",
        "ci",
        "chore",
        "revert",
      ],
    ],
  },
};
