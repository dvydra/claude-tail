import Foundation
import Testing
@testable import EntireTailKit

struct ShortTimeTests {
    @Test func buckets() {
        let now = Date(timeIntervalSince1970: 1_000_000)
        let ago = { (s: Int64) in ShortTime.ago(1_000_000 - s, now: now) }
        #expect(ago(0) == "now")
        #expect(ago(59) == "now")
        #expect(ago(60) == "1m")
        #expect(ago(3599) == "59m")
        #expect(ago(3600) == "1h")
        #expect(ago(86400 * 3) == "3d")
        #expect(ago(86400 * 21) == "3w")
        #expect(ago(-30) == "now") // a clock a little ahead of ours
    }
}
