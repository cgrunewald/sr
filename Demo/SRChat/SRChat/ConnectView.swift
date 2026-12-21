import SRClient
import SwiftData
import SwiftUI
import VisionKit

/// Pairs the app with an sr server: scan the code from `sr daemon pair`,
/// paste its link, or type an address and key.
struct ConnectView: View {
    /// A link or a discovered address to start from.
    let prefill: PairingLink?
    /// Whether the view was presented over the app and can be cancelled.
    var isSheet = false

    @Environment(AppModel.self) private var app
    @Environment(\.modelContext) private var context
    @Environment(\.dismiss) private var dismiss
    @State private var address = ""
    @State private var key = ""
    @State private var name: String?
    @State private var isScanning = false
    @State private var isConnecting = false
    @State private var failure: String?

    private var canConnect: Bool { !address.isEmpty && !key.isEmpty && !isConnecting }

    var body: some View {
        Form {
            Section {
                VStack(alignment: .leading, spacing: 10) {
                    Label("Use your Claude and Codex subscriptions from this device.", systemImage: "bubble.left.and.text.bubble.right")
                        .font(.headline)
                    Text("On the computer that runs sr, on your tailnet:")
                        .foregroundStyle(.secondary)
                    Text("sr daemon install --tailscale\nsr daemon pair")
                        .font(.callout.monospaced())
                        .padding(10)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .background(.quaternary, in: .rect(cornerRadius: 8))
                    Text("Then scan the code it shows. This device must be connected to the same tailnet in the Tailscale app.")
                        .foregroundStyle(.secondary)
                }
                .padding(.vertical, 4)
            }

            if QRScanner.isAvailable {
                Section {
                    Button("Scan Pairing Code", systemImage: "qrcode.viewfinder") { isScanning = true }
                }
            }

            Section {
                TextField("Pairing link or server address", text: $address, axis: .vertical)
                    .textInputAutocapitalization(.never)
                    .autocorrectionDisabled()
                    .keyboardType(.URL)
                    .onChange(of: address) { _, new in adopt(link: new) }
                SecureField("API key", text: $key)
                PasteButton(payloadType: String.self) { strings in
                    if let text = strings.first { address = text }
                }
            } header: {
                Text("Or enter it")
            } footer: {
                Text("The link starts with sr://pair. The key is printed by “sr daemon key”.")
            }

            if let failure {
                Section {
                    Label(failure, systemImage: "exclamationmark.triangle")
                        .foregroundStyle(.red)
                }
            }

            Section {
                Button(action: connect) {
                    HStack {
                        Text(isConnecting ? "Connecting…" : "Connect")
                        Spacer()
                        if isConnecting { ProgressView() }
                    }
                }
                .disabled(!canConnect)
            }
        }
        .navigationTitle("Connect to sr")
        .navigationBarTitleDisplayMode(.inline)
        .toolbar {
            if isSheet {
                ToolbarItem(placement: .cancellationAction) { Button("Cancel") { dismiss() } }
            }
        }
        .sheet(isPresented: $isScanning) {
            QRScanner { text in
                isScanning = false
                guard let link = PairingLink(text) else {
                    failure = "That code is not an sr pairing code."
                    return
                }
                apply(link)
                connect()
            }
            .ignoresSafeArea()
        }
        .onAppear {
            if let prefill { apply(prefill) }
        }
        .onChange(of: prefill) { _, new in
            if let new { apply(new) }
        }
    }

    private func apply(_ link: PairingLink) {
        address = link.serverURL.absoluteString
        if !link.apiKey.isEmpty { key = link.apiKey }
        name = link.name
    }

    /// If the address field holds a whole pairing link, split it up.
    private func adopt(link text: String) {
        if let link = PairingLink(text) { apply(link) }
    }

    private func connect() {
        var text = address.trimmingCharacters(in: .whitespacesAndNewlines)
        if !text.contains("://") { text = "https://" + text }
        guard let url = URL(string: text), url.host != nil else {
            failure = "That is not a valid address."
            return
        }
        failure = nil
        isConnecting = true
        Task {
            do {
                try await app.pair(url: url, apiKey: key.trimmingCharacters(in: .whitespacesAndNewlines),
                                   name: name, in: context)
                if isSheet { dismiss() }
            } catch {
                failure = AppModel.describe(error)
            }
            isConnecting = false
        }
    }
}

/// The camera, reading QR codes.
struct QRScanner: UIViewControllerRepresentable {
    let onScan: (String) -> Void

    @MainActor static var isAvailable: Bool { DataScannerViewController.isSupported }

    func makeCoordinator() -> Coordinator { Coordinator(onScan: onScan) }

    func makeUIViewController(context: Context) -> DataScannerViewController {
        let scanner = DataScannerViewController(
            recognizedDataTypes: [.barcode(symbologies: [.qr])], isHighlightingEnabled: true)
        scanner.delegate = context.coordinator
        try? scanner.startScanning()
        return scanner
    }

    func updateUIViewController(_ scanner: DataScannerViewController, context: Context) {}

    static func dismantleUIViewController(_ scanner: DataScannerViewController, coordinator: Coordinator) {
        scanner.stopScanning()
    }

    @MainActor final class Coordinator: NSObject, DataScannerViewControllerDelegate {
        let onScan: (String) -> Void
        private var done = false

        init(onScan: @escaping (String) -> Void) { self.onScan = onScan }

        func dataScanner(_ scanner: DataScannerViewController, didAdd added: [RecognizedItem], allItems: [RecognizedItem]) {
            guard !done else { return }
            for case .barcode(let code) in added {
                if let text = code.payloadStringValue {
                    done = true
                    onScan(text)
                    return
                }
            }
        }
    }
}
