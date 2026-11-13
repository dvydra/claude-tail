import Foundation
import Testing
@testable import EntireTailKit

struct TimelineTests {
    func rec(_ start: Int64, _ end: Int64) -> Record { Record(kind: .agent, start: start, end: end) }
    func line(_ offset: Int64, _ text: String) -> TrailLine { TrailLine(text: text, sev: "bad", offset: offset, at: 0) }

    @Test func linesLandAfterTheRecordsBeforeThem() {
        // Records cover bytes 100..400. A line printed when the tail had read
        // to 200 sits after the first record; one at 400 after the last.
        let recs = [rec(100, 200), rec(200, 300), rec(300, 400)]
        let items = Timeline.merge(records: recs, lines: [line(400, "late"), line(200, "mid")])
        #expect(items == [.record(0), .trail(line(200, "mid")), .record(1), .record(2), .trail(line(400, "late"))])
    }

    @Test func linesBeforeTheWindowAreLeftOut() {
        let items = Timeline.merge(records: [rec(100, 200)], lines: [line(50, "old")])
        #expect(items == [.record(0)])
    }

    @Test func noLinesIsJustRecords() {
        #expect(Timeline.merge(records: [rec(0, 1), rec(1, 2)], lines: []) == [.record(0), .record(1)])
    }
}
