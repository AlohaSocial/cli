Output post.gif
Set Shell "bash"
Set FontSize 15
Set Width 1200
Set Height 640
Set Padding 24
Set Theme "Catppuccin Mocha"
Set TypingSpeed 40ms
Set WindowBar Colorful
Source init.tape
Type `aloha post --media evening-sea.jpg --alt "The sun setting into a calm violet sea" "Last light over the bay tonight 🌅 #sunset"`
Sleep 600ms
Enter
Sleep 4s
Type "aloha feed -n 1"
Sleep 300ms
Enter
Sleep 3s
Type "aloha favorite @1 && aloha save @1"
Sleep 300ms
Enter
Sleep 4s
