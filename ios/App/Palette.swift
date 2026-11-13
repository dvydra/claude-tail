import EntireTailKit
import SwiftUI

/// The colours the app draws with: one of entire-tail's themes, or the
/// system's own when the theme is "System".
struct Palette {
    var background: Color?
    var text: Color
    var user: Color
    var agent: Color
    var dim: Color
    var heading: Color
    var code: Color
    var codeBackground: Color
    var strong: Color
    var link: Color
    var quote: Color
    /// Set for a theme: they're all dark.
    var scheme: ColorScheme?

    static let system = Palette(
        background: nil, text: .primary, user: .accentColor, agent: .accentColor, dim: .secondary,
        heading: .primary, code: .primary, codeBackground: Color.secondary.opacity(0.12), strong: .primary,
        link: .accentColor, quote: .secondary, scheme: nil)

    init(background: Color?, text: Color, user: Color, agent: Color, dim: Color, heading: Color, code: Color,
         codeBackground: Color, strong: Color, link: Color, quote: Color, scheme: ColorScheme?) {
        self.background = background; self.text = text; self.user = user; self.agent = agent; self.dim = dim
        self.heading = heading; self.code = code; self.codeBackground = codeBackground; self.strong = strong
        self.link = link; self.quote = quote; self.scheme = scheme
    }

    init(_ t: TailTheme?) {
        guard let t else { self = .system; return }
        self.init(background: Color(hex: t.background), text: Color(hex: t.text), user: Color(hex: t.user),
                  agent: Color(hex: t.agent), dim: Color(hex: t.dim), heading: Color(hex: t.heading),
                  code: Color(hex: t.code), codeBackground: Color(hex: t.codeBackground), strong: Color(hex: t.strong),
                  link: Color(hex: t.link), quote: Color(hex: t.quote), scheme: .dark)
    }
}

extension Color {
    init(hex: String) {
        let (r, g, b) = rgb(hex) ?? (0.5, 0.5, 0.5)
        self.init(red: r, green: g, blue: b)
    }
}

private struct PaletteKey: EnvironmentKey {
    static let defaultValue = Palette.system
}

extension EnvironmentValues {
    var palette: Palette {
        get { self[PaletteKey.self] }
        set { self[PaletteKey.self] = newValue }
    }
}

extension View {
    /// Paints a screen in the theme: its background behind lists and scroll
    /// views, and the dark scheme so system controls match.
    @ViewBuilder func themed(_ p: Palette) -> some View {
        if let bg = p.background {
            self.scrollContentBackground(.hidden)
                .background(bg.ignoresSafeArea())
                .preferredColorScheme(p.scheme)
                .foregroundStyle(p.text)
        } else {
            self
        }
    }
}
