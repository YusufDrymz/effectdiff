# Regenerate with: make build && docs/demo/prepare.sh /tmp/shop && vhs docs/demo/demo.tape
Output docs/demo/demo.gif
Set Shell bash
Set FontSize 18
Set Width 1180
Set Height 530
Set Padding 24
Set Theme "GitHub Dark"
Set TypingSpeed 45ms

Hide
Type `export PATH="$PWD/bin:$PATH" PS1='$ ' GIT_PAGER=cat EFFECTDIFF_LANG=en && cd /tmp/shop && clear` Enter
Sleep 500ms
Show

Type "git diff --stat" Enter
Sleep 2s
Type "effectdiff run" Enter
Wait+Screen@25s /report.html/
Sleep 6s
Type "clear && effectdiff show F1" Enter
Sleep 7s
