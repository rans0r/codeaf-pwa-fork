# The phone app

## How do I use codeaf from my phone — codeaf pwa and tailscale serve

The codeaf-pwa fork adds `codeaf pwa`, a small server that puts this machine's conversations in a web app you can install on a phone. It listens on `127.0.0.1:8443` and nowhere else; `tailscale serve` carries it to the devices on your tailnet over HTTPS.

```
codeaf pwa --repo ~/code/api --root ~/code --static ~/codeaf-pwa-ui/dist --allow-login you@example.com
tailscale serve --bg http://127.0.0.1:8443
```

`--repo` names one workspace the phone may open and `--root` offers every git repository directly inside a folder. With neither, the repository you are standing in is the one offered. `--allow-login` lets in only the tailnet logins you list. Without it, anyone who can reach the port gets in.

## Is the phone a separate chat — the same conversation, another window

No. The phone opens each workspace through the same engine a terminal window in that folder uses, so the phone and the terminal are two windows on one conversation. Arriving does not take the keyboard. Sending a message from the phone does, the way typing in a second terminal would, and the terminal shows `typing from phone`.

A turn keeps running when the phone locks. When it comes back it is sent what it missed, or the whole conversation if it was away too long, and approvals that waited for you are still there to answer.

## What does the phone not do yet — slash commands

The phone sends messages, answers questions and approvals, stops a turn and switches between workspaces. It can also do what `/effort`, `/model`, `/rewind` and `/task <brief>` do in a terminal: set how hard the model thinks, switch the model, cut the conversation back to an earlier message, and start a background task. A rewind waits until no turn is running. Other slash commands, such as `/compact`, are still typed in a terminal; typed into the phone's message box they reach the model as ordinary words.
