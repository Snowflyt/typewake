# typewake

Work follows `nomoreshit`: name things for what they do, keep control flow visible, and extract helpers only when they make the caller easier to read. Leave a blank line between function and type definitions and between distinct phases of longer functions. Comment intent and invariants.

- Use Go for checker instrumentation and native Node.js TypeScript for tooling. Use NodeNext, two-space indentation, double quotes, semicolons, and trailing commas. Keep related imports together.
- Keep command and build glue in `package.json`. Draft long inline programs as readable TypeScript, format and lint them, then flatten them with spaces. Use single quotes inside the inline code to keep shell quoting readable across Windows, macOS, and Linux. Keep tests as source files. No Python.
- If native C++ code is added, use the LLVM-based style: two-space indentation, 100 columns, and separate standard, platform, and project includes.
- Keep typewake terminal-first: plain commands for people and JSON for tools. Keep any interactive mode a small command prompt.
- Keep upstream changes in one patch per supported TypeScript version. Reuse the trace implementation across versions. Run the trace and stock compiler comparisons when changing a compiler patch.
- Use focused commits such as `🔧 build: Add compiler build` and `🧪 test: Check conditional traces`.
