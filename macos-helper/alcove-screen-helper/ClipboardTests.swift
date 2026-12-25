// Build with Clipboard.swift alone (internal/screen/clipboard_darwin_test.go).
// It works on a pasteboard of its own and never touches the user's.
#if SCREEN_CLIPBOARD_TEST
  import AppKit

  @main
  struct ClipboardTests {
    static func check(_ ok: Bool, _ what: String) {
      if !ok {
        print("FAIL: " + what)
        exit(1)
      }
    }

    static func main() {
      let board = NSPasteboard.withUniqueName()
      defer { board.releaseGlobally() }

      board.clearContents()
      check(readClipboard(board).text.isEmpty, "empty")
      check(writeClipboard("复制 😀\n第二行", to: board), "write")
      let plain = readClipboard(board)
      check(plain.text == "复制 😀\n第二行" && !plain.truncated && !plain.concealed, "round trip")

      for type in ["org.nspasteboard.ConcealedType", "org.nspasteboard.TransientType"] {
        board.clearContents()
        let item = NSPasteboardItem()
        item.setString("secret", forType: .string)
        item.setString("", forType: .init(type))
        board.writeObjects([item])
        let hidden = readClipboard(board)
        check(hidden.concealed && hidden.text.isEmpty && !hidden.truncated, type)
      }

      // Writing after a password leaves no mark of it.
      check(writeClipboard("next", to: board) && readClipboard(board).text == "next", "after a password")

      board.clearContents()
      board.setData(Data([1, 2, 3]), forType: .png)
      let picture = readClipboard(board)
      check(picture.text.isEmpty && !picture.concealed, "a picture")

      let exact = String(repeating: "x", count: clipboardLimit)
      check(writeClipboard(exact, to: board) && !readClipboard(board).truncated, "exactly the limit")
      check(writeClipboard("a" + String(repeating: "字", count: clipboardLimit), to: board), "write much")
      let long = readClipboard(board)
      check(long.truncated && long.text.utf8.count <= clipboardLimit && long.text.utf8.count > clipboardLimit - 3, "cut")
      check(long.text.dropFirst().allSatisfy { $0 == "字" }, "split a character")
      print("ok")
    }
  }
#endif
