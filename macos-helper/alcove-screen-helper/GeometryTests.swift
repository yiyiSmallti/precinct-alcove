// Built with Geometry.swift alone (internal/screen/clipboard_darwin_test.go).
#if SCREEN_GEOMETRY_TEST
  import Foundation

  @main
  struct GeometryTests {
    static func check(_ ok: Bool, _ what: String) {
      if !ok {
        print("FAIL: " + what)
        exit(1)
      }
    }

    static func main() {
      func size(_ w: Double, _ h: Double, _ most: Int) -> String {
        let s = pictureSize(CGSize(width: w, height: h), most: most)
        return "\(s.width)x\(s.height)"
      }
      check(size(3024, 1964, 0) == "3024x1964", "a MacBook at its own pixels")
      check(size(3024, 1964, 1920) == "1920x1246", "auto")
      check(size(1440, 900, 1920) == "1440x900", "never enlarged")
      check(size(5120, 2880, 0) == "4096x2304", "a 5K display")
      check(size(1022, 2216, 1280) == "590x1280", "upright: the longer side counts")
      let square = pictureSize(CGSize(width: 4000, height: 4000), most: 0)
      check(square.width * square.height <= 4096 * 2304 && square.width % 2 == 0, "within the level")

      check(fitted(CGSize(width: 500, height: 1000), into: CGSize(width: 1512, height: 900)) == CGSize(width: 450, height: 900), "shape kept")
      check(fitted(CGSize(width: 500, height: 800), into: CGSize(width: 1512, height: 900)) == CGSize(width: 500, height: 800), "as asked")
      let room = CGRect(x: -500, y: 30, width: 500, height: 900)
      check(placed(CGRect(x: 100, y: 100, width: 800, height: 600), in: room) == CGRect(x: -500, y: 100, width: 500, height: 600), "narrowed")
      check(placed(CGRect(x: -900, y: 0, width: 300, height: 400), in: room) == CGRect(x: -500, y: 30, width: 300, height: 400), "moved")

      check(phoneDisplaySize(511.7, 1101) == CGSize(width: 510, height: 1100), "even")
      check(roomyDisplaySize(CGSize(width: 510, height: 980)) == CGSize(width: 540, height: 1038), "large enough for 2×")
      check(roomyDisplaySize(CGSize(width: 1100, height: 600)) == CGSize(width: 1100, height: 600), "large enough already")
      check(roomyDisplaySize(CGSize(width: 2048, height: 200)) == CGSize(width: 2048, height: 540), "within the limit")
      check(phoneDisplaySize(100, 900) == nil && phoneDisplaySize(.nan, 900) == nil && phoneDisplaySize(400, 9000) == nil, "absurd")
      check(besideOrigin(CGSize(width: 400, height: 800), others: [CGRect(x: 0, y: 0, width: 1512, height: 982), CGRect(x: -1920, y: -98, width: 1920, height: 1080)])
        == CGPoint(x: -2320, y: -98), "left of all")

      // Corners and the middle, on a display that is not at the origin.
      let shown = CGRect(x: -1920, y: 200, width: 1920, height: 1080)
      check(spot(0, 0, in: shown) == CGPoint(x: -1920, y: 200), "top left")
      check(spot(1, 1, in: shown) == CGPoint(x: -1, y: 1279), "bottom right stays on it")
      check(spot(0.5, 0.5, in: shown) == CGPoint(x: -960, y: 740), "middle")
      check(spot(.nan, 7, in: shown) == CGPoint(x: -960, y: 1279), "nonsense")

      // A still screen: looked at less and less often, never given up.
      var watch = CaptureWatch(), now = 0.0, looks = 0
      watch.started(at: now)
      watch.heard(at: 0.1)
      while now < 1000 {
        now += 0.25
        switch watch.judge(at: now) {
        case .fine: break
        case .dead: check(false, "a still screen was given up")
        case .restart:
          looks += 1
          watch.started(at: now, byWatch: true)
          watch.heard(at: now + 0.1)
        }
      }
      check(looks > 3 && looks < 25, "looked \(looks) times")
      // A click that shows nothing is looked into at once, but not each one.
      watch.started(at: 2000)
      watch.heard(at: 2000.1)
      watch.poked(at: 2002)
      check(watch.judge(at: 2006) == .fine, "just started")
      watch.heard(at: 2021)
      watch.poked(at: 2022)
      check(watch.judge(at: 2024) == .fine, "time to show")
      check(watch.judge(at: 2025) == .restart, "the click showed nothing")

      // A dead one: three starts without a picture end it.
      watch = CaptureWatch()
      watch.started(at: 0)
      check(watch.judge(at: 2) == .fine, "time to answer")
      check(watch.judge(at: 3) == .restart, "first")
      watch.started(at: 3, byWatch: true)
      check(watch.judge(at: 6) == .restart, "second")
      watch.started(at: 6, byWatch: true)
      watch.excused(at: 100)
      check(watch.judge(at: 101) == .fine, "asleep")
      check(watch.judge(at: 103) == .dead, "third")
      print("ok")
    }
  }
#endif
