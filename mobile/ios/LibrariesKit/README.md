# Libraries.dev on mobile

Vendored from [Jakubantalik/Libraries.dev](https://github.com/Jakubantalik/Libraries.dev/tree/d25a1ec56affa146096b509626b2eb87ce8d1587) under MIT.
Each Sources directory is the unmodified module from the corresponding
packages/*/ports/ios/*Kit/Sources directory. Copy only the modules listed in
Package.swift on updates. Keep the bundled license in AlcoveMobile in sync.
Use Xcode with the Metal toolchain to build the shader resources.

| Library | iOS integration |
| --- | --- |
| Border beam | Focused and sending composers |
| Thinking orbs | Existing sibling package in mobile/ThinkingOrbsKit, running tasks |
| Bot avatars | Synced bots without an assigned avatar |
| Liquid metal | Send button rim, device tilt disabled |
| Voice glow and Voice ring | Listening state driven by PhoneSpeech levels |
| Distortion waves | Pairing emblem when switching to manual code entry |
| Gooey | Native stretch animation behind the message filter labels |
| Image generation | Native mosaic reveal on image previews |

Gooey and Image generation are React effects. The native adaptations in
InteractionSurfaces.swift use SwiftUI shapes and Canvas. The Android client
uses its own drawables, views and existing Orb renderer. No model weights
or additional audio sessions are required.
