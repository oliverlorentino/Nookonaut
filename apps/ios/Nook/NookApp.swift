import SwiftUI

@main
struct NookApp: App {
    var body: some Scene {
        WindowGroup {
            Face(mood: .idle, mouth: 0)
                .background(.black)
                .preferredColorScheme(.dark)
        }
    }
}
