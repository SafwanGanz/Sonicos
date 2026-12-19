package static

import "embed"

//go:embed index.html
var IndexHTML []byte

//go:embed console.css
var ConsoleCSS []byte

//go:embed console.js
var ConsoleJS []byte

//go:embed fonts
var Fonts embed.FS
