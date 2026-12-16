Set Shell "bash"
Set FontSize 15
Set Width 1200
Set Height 760
Set Padding 24
Set Theme "Catppuccin Mocha"
Set TypingSpeed 40ms
Set WindowBar Colorful
Source init.tape
Hide
Type "export ALOHA_CONFIG_DIR=$(mktemp -d) && clear"
Enter
Sleep 300ms
Show
Type "aloha login localhost:8130"
Sleep 300ms
Enter
Sleep 5s
Screenshot login.png
Ctrl+C
Sleep 500ms
