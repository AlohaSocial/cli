Set Shell "bash"
Set FontSize 15
Set Width 1200
Set Height 470
Set Padding 24
Set Theme "Catppuccin Mocha"
Set TypingSpeed 40ms
Set WindowBar Colorful
Source init.tape
Type `aloha feed global -n 8 --json | jq -r '.[] | "\(.account.acct)\t\(.url)"'`
Sleep 300ms
Enter
Sleep 3s
Type `aloha activities --json | jq -c 'group_by(.type) | map({(.[0].type): length}) | add'`
Sleep 300ms
Enter
Sleep 3s
Screenshot json.png
