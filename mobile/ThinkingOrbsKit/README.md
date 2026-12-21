# ThinkingOrbsKit

The dotted thinking orbs the iOS app shows while a turn works (the live line
under a conversation). Copied unchanged from
[Libraries.dev](https://github.com/Jakubantalik/Libraries.dev)
`packages/thinking-orbs/ports/ios/ThinkingOrbsKit/Sources`, MIT licensed
(`LICENSE`). Only `Package.swift` is ours: it drops the upstream test target,
whose golden vectors live outside this folder.

The desktop app draws the same orbs from a Go port of this engine
(`internal/orb`).

To update, copy the upstream `Sources/ThinkingOrbsKit` over this one and
build the app.
