import Foundation
import XCTest
@testable import AlcoveKit

final class TaskAlertTests: XCTestCase {
    func testLiveAlert() {
        func decode(_ payload: String) -> RemoteNotification? {
            RemoteNotification.decode(method: "remote.taskAlert", line: Data(payload.utf8))
        }
        guard case .taskAlert(let text) = decode(#"{"params":{"id":"a","at":123,"message":"Index：已收到任务"}}"#) else {
            return XCTFail("missing task alert")
        }
        XCTAssertEqual(text.message, "Index：已收到任务")
        XCTAssertNil(decode(#"{"params":{"message":""}}"#))
        XCTAssertNil(decode(#"{"params":{}}"#))
    }
}
