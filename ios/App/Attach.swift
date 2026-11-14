import EntireTailKit
import PhotosUI
import SwiftUI
import UIKit
import UniformTypeIdentifiers

/// The composer's `+`: Photos, Files, Camera and Paste. Each pick is handed
/// back as bytes and a file name; images arrive as JPEG (Claude can't read
/// HEIC) no larger than 2048px on the long side.
struct AttachButton: View {
    let onPick: (Data, String) -> Void
    @State private var showPhotos = false
    @State private var showFiles = false
    @State private var showCamera = false
    @State private var photoItems: [PhotosPickerItem] = []

    var body: some View {
        Menu {
            Button("Photos", systemImage: "photo.on.rectangle") { showPhotos = true }
            Button("Files", systemImage: "folder") { showFiles = true }
            if UIImagePickerController.isSourceTypeAvailable(.camera) {
                Button("Camera", systemImage: "camera") { showCamera = true }
            }
            Button("Paste image", systemImage: "doc.on.clipboard") { pasteImage() }
                .disabled(!UIPasteboard.general.hasImages)
        } label: {
            Image(systemName: "plus.circle.fill")
                .font(.title)
                .symbolRenderingMode(.hierarchical)
        }
        .accessibilityLabel("Attach")
        .photosPicker(isPresented: $showPhotos, selection: $photoItems, maxSelectionCount: 5, matching: .images)
        .onChange(of: photoItems) { _, items in
            guard !items.isEmpty else { return }
            photoItems = []
            Task {
                for item in items {
                    if let data = try? await item.loadTransferable(type: Data.self), let jpeg = AttachImage.jpeg(data) {
                        onPick(jpeg, "photo.jpg")
                    }
                }
            }
        }
        .fileImporter(isPresented: $showFiles, allowedContentTypes: [.item], allowsMultipleSelection: true) { result in
            guard case let .success(urls) = result else { return }
            for url in urls {
                let scoped = url.startAccessingSecurityScopedResource()
                defer { if scoped { url.stopAccessingSecurityScopedResource() } }
                guard let data = try? Data(contentsOf: url) else { continue }
                let (bytes, name) = AttachImage.readable(data, name: url.lastPathComponent)
                onPick(bytes, name)
            }
        }
        .fullScreenCover(isPresented: $showCamera) {
            CameraPicker { image in
                if let jpeg = AttachImage.jpeg(image) { onPick(jpeg, "camera.jpg") }
            }
            .ignoresSafeArea()
        }
    }

    private func pasteImage() {
        if let image = UIPasteboard.general.image, let jpeg = AttachImage.jpeg(image) {
            onPick(jpeg, "pasted.jpg")
        }
    }
}

enum AttachImage {
    static let maxSide: CGFloat = 2048

    static func jpeg(_ data: Data) -> Data? {
        UIImage(data: data).flatMap(jpeg)
    }

    static func jpeg(_ image: UIImage) -> Data? {
        let long = max(image.size.width, image.size.height)
        guard long > maxSide else { return image.jpegData(compressionQuality: 0.85) }
        let scale = maxSide / long
        let size = CGSize(width: image.size.width * scale, height: image.size.height * scale)
        let format = UIGraphicsImageRendererFormat()
        format.scale = 1
        let resized = UIGraphicsImageRenderer(size: size, format: format).image { _ in
            image.draw(in: CGRect(origin: .zero, size: size))
        }
        return resized.jpegData(compressionQuality: 0.85)
    }

    /// A file from Files as Claude can read it: an image in a format it can't
    /// (HEIC, TIFF…) becomes JPEG; everything else is passed through.
    static func readable(_ data: Data, name: String) -> (Data, String) {
        let ext = (name as NSString).pathExtension.lowercased()
        let fine = ["png", "jpg", "jpeg", "gif", "webp"]
        guard let type = UTType(filenameExtension: ext), type.conforms(to: .image), !fine.contains(ext),
              let jpeg = jpeg(data) else { return (data, name) }
        return (jpeg, ((name as NSString).deletingPathExtension) + ".jpg")
    }
}

/// UIKit's camera, since SwiftUI has none.
struct CameraPicker: UIViewControllerRepresentable {
    let onImage: (UIImage) -> Void
    @Environment(\.dismiss) private var dismiss

    func makeUIViewController(context: Context) -> UIImagePickerController {
        let c = UIImagePickerController()
        c.sourceType = .camera
        c.delegate = context.coordinator
        return c
    }

    func updateUIViewController(_: UIImagePickerController, context _: Context) {}

    func makeCoordinator() -> Coordinator { Coordinator(self) }

    final class Coordinator: NSObject, UIImagePickerControllerDelegate, UINavigationControllerDelegate {
        let parent: CameraPicker
        init(_ parent: CameraPicker) { self.parent = parent }

        func imagePickerController(_: UIImagePickerController, didFinishPickingMediaWithInfo info: [UIImagePickerController.InfoKey: Any]) {
            if let image = info[.originalImage] as? UIImage { parent.onImage(image) }
            parent.dismiss()
        }

        func imagePickerControllerDidCancel(_: UIImagePickerController) { parent.dismiss() }
    }
}

/// The picked files above the composer: a spinner while uploading, red when
/// the upload failed, an x to drop one.
struct AttachmentChips: View {
    let attachments: [Attachment]
    let onRemove: (Attachment.ID) -> Void

    var body: some View {
        ScrollView(.horizontal, showsIndicators: false) {
            HStack(spacing: 6) {
                ForEach(attachments) { a in
                    HStack(spacing: 4) {
                        if a.failed != nil {
                            Image(systemName: "exclamationmark.triangle.fill").foregroundStyle(.red)
                        } else if a.path == nil {
                            ProgressView().controlSize(.mini)
                        } else {
                            Image(systemName: "paperclip")
                        }
                        Text(a.failed ?? a.name).lineLimit(1)
                        Button { onRemove(a.id) } label: { Image(systemName: "xmark.circle.fill") }
                            .buttonStyle(.plain)
                            .foregroundStyle(.secondary)
                            .accessibilityLabel("Remove \(a.name)")
                    }
                    .font(.caption)
                    .padding(.horizontal, 8)
                    .padding(.vertical, 5)
                    .background(Capsule().fill(.fill.tertiary))
                }
            }
        }
    }
}
