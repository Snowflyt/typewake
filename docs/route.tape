Output docs/route.gif

Set Shell "bash"
Set Theme "Catppuccin Mocha"
Set FontSize 16
Set Width 1500
Set Height 390
Set Padding 20
Set TypingSpeed 18ms

Hide
Type "export PS1='$ '; clear"
Enter
Sleep 400ms
Show

Type "./dist/typewake trace examples/route.ts:5:15"
Enter
Sleep 3600ms
Type `./dist/typewake trace examples/route.ts:5 --probe 'RouteParams<"/org/:orgId/user/:userId/">'`
Enter
Sleep 5500ms
