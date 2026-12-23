import SwiftUI
import UIKit

let variantB = ProcessInfo.processInfo.environment["APP_VARIANT"] == "buggy"

// MARK: Model

struct Parcel: Codable, Identifiable, Hashable {
    let id: Int
    let residentId: Int
    let resident: String
    let flat: String
    let carrier: String
    let shelf: String
    let note: String
    let arrived: String
    let takenBy: String?
    let takenAt: String?
}

struct Message: Codable, Identifiable, Hashable {
    let id: Int
    let text: String
    let at: String
}

struct Resident: Codable, Identifiable, Hashable {
    let id: Int
    let name: String
    let flat: String
    let code: String
    let messages: [Message]
}

func moment(_ stamp: String?) -> String {
    let reader = ISO8601DateFormatter()
    reader.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
    guard let stamp, let date = reader.date(from: stamp) else { return "Unknown" }
    return date.formatted(.dateTime.day().month().hour().minute())
}

// MARK: Server

enum DeskError: LocalizedError {
    case unreachable, trouble, refused(String)

    var errorDescription: String? {
        switch self {
        case .unreachable: "The desk server cannot be reached. Check the connection and try again."
        case .trouble: "The desk server had a problem. Try again in a moment."
        case .refused(let words): words
        }
    }
}

enum Server {
    static let base = (ProcessInfo.processInfo.environment["AF_BASE_URL"] ?? "http://127.0.0.1:4310")
        .trimmingCharacters(in: CharacterSet(charactersIn: "/"))

    private struct Failure: Decodable {
        struct Inner: Decodable { let message: String }
        let error: Inner
    }

    static func ask<T: Decodable>(_ path: String, send body: [String: Any]? = nil) async throws -> T {
        guard let url = URL(string: base + path) else { throw DeskError.unreachable }
        var request = URLRequest(url: url, cachePolicy: .reloadIgnoringLocalCacheData, timeoutInterval: 15)
        if let body {
            request.httpMethod = "POST"
            request.setValue("application/json", forHTTPHeaderField: "Content-Type")
            request.httpBody = try JSONSerialization.data(withJSONObject: body)
        }
        let data: Data, response: URLResponse
        do {
            (data, response) = try await URLSession.shared.data(for: request)
        } catch let problem as URLError where problem.code == .cancelled {
            throw CancellationError()
        } catch is CancellationError {
            throw CancellationError()
        } catch {
            throw DeskError.unreachable
        }
        let status = (response as? HTTPURLResponse)?.statusCode ?? 0
        guard (200..<300).contains(status) else {
            if (400..<500).contains(status), let told = try? JSONDecoder().decode(Failure.self, from: data) {
                throw DeskError.refused(told.error.message)
            }
            throw DeskError.trouble
        }
        do { return try JSONDecoder().decode(T.self, from: data) } catch { throw DeskError.trouble }
    }
}

struct HandoverDraft { var takenBy = ""; var code = ""; var sawId = false }

@Observable
final class Desk {
    var changes = 0
    var messages: [Int: String] = [:]
    var handovers: [Int: HandoverDraft] = [:]
}

// MARK: Look

extension Color {
    static func pair(_ light: UInt32, _ dark: UInt32) -> Color {
        Color(UIColor { traits in
            let hex = traits.userInterfaceStyle == .dark ? dark : light
            return UIColor(red: CGFloat(hex >> 16 & 255) / 255, green: CGFloat(hex >> 8 & 255) / 255,
                           blue: CGFloat(hex & 255) / 255, alpha: 1)
        })
    }
    static let ink = pair(0x1D4E89, 0xA9CBF5)
    static let onInk = pair(0xFFFFFF, 0x0B2038)
    static let quiet = pair(0x53585C, 0xB9BEC2)
    static let alarm = pair(0xB3261E, 0xFFB4AB)
}

struct WideButton: View {
    let title: String
    var busyTitle = "Sending"
    var busy = false
    let action: () -> Void

    var body: some View {
        Button(action: action) {
            HStack(spacing: 10) {
                if busy { ProgressView().tint(Color.onInk) }
                Text(busy ? busyTitle : title).font(.headline).multilineTextAlignment(.center)
            }
            .foregroundStyle(Color.onInk)
            .padding(12)
            .frame(maxWidth: .infinity, minHeight: 50)
            .background(Color.ink, in: RoundedRectangle(cornerRadius: 10))
        }
        .buttonStyle(.plain)
        .disabled(busy)
        .listRowInsets(EdgeInsets())
        .listRowBackground(Color.clear)
    }
}

struct Problem: View {
    let words: String
    var retry: (() -> Void)?

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            Label(words, systemImage: "exclamationmark.triangle").foregroundStyle(Color.alarm)
            if let retry { Button("Try again", action: retry).frame(minHeight: 44) }
        }
        .onAppear { UIAccessibility.post(notification: .announcement, argument: words) }
    }
}

// MARK: Parcels

struct ParcelsView: View {
    @Environment(Desk.self) private var desk
    @State private var path = NavigationPath()
    @State private var parcels: [Parcel]?
    @State private var problem: String?
    @State private var updated: Date?
    @State private var collected = false
    @State private var search = ""
    @State private var logging = false

    private var shown: [Parcel] {
        (parcels ?? []).filter { parcel in
            (parcel.takenAt != nil) == collected
                && (search.isEmpty || [parcel.resident, parcel.flat, parcel.shelf, parcel.carrier]
                    .contains { $0.localizedCaseInsensitiveContains(search) })
        }
    }

    var body: some View {
        NavigationStack(path: $path) {
            List {
                Section {
                    Picker("Show", selection: $collected) {
                        Text("Waiting").tag(false)
                        Text("Collected").tag(true)
                    }
                    .pickerStyle(.segmented)
                }
                if let problem {
                    Section { Problem(words: problem) { Task { await load() } } }
                }
                Section {
                    if parcels == nil && problem == nil {
                        HStack(spacing: 10) { ProgressView(); Text("Loading parcels") }
                    } else if parcels != nil && shown.isEmpty {
                        Text(!search.isEmpty ? "No parcel matches \(search)."
                             : collected ? "Nothing has been collected yet." : "Nothing is waiting at the desk.")
                            .foregroundStyle(Color.quiet)
                    }
                    ForEach(shown) { parcel in
                        NavigationLink(value: parcel) {
                            VStack(alignment: .leading, spacing: 2) {
                                Text(parcel.resident).font(.headline)
                                Text("Flat \(parcel.flat), shelf \(parcel.shelf), \(parcel.carrier)")
                                    .font(.subheadline).foregroundStyle(Color.quiet)
                            }
                        }
                    }
                } footer: {
                    if let updated {
                        Text("Updated at \(updated.formatted(date: .omitted, time: .standard))").foregroundStyle(Color.quiet)
                    }
                }
            }
            .navigationTitle("Parcels")
            .searchable(text: $search, prompt: "Name, flat or shelf")
            .refreshable { await load() }
            .task(id: desk.changes) { await load() }
            .navigationDestination(for: Parcel.self) { ParcelView(parcel: $0, path: $path) }
            .navigationDestination(for: Handing.self) { HandoverView(parcel: $0.parcel, path: $path) }
            .navigationDestination(for: Receipt.self) { ReceiptView(parcel: $0.parcel, path: $path) }
            .toolbar {
                ToolbarItem(placement: .topBarLeading) {
                    Button { Task { await load() } } label: { Label("Refresh", systemImage: "arrow.clockwise") }
                }
                ToolbarItem(placement: .topBarTrailing) {
                    Button { logging = true } label: { Label("Log a parcel", systemImage: "plus") }
                }
            }
            .sheet(isPresented: $logging) { LogView() }
        }
    }

    private func load() async {
        if variantB {
            parcels = (try? await Server.ask("/parcels")) ?? []
            updated = Date()
            return
        }
        do {
            parcels = try await Server.ask("/parcels")
            updated = Date()
            problem = nil
        } catch is CancellationError {
        } catch {
            problem = error.localizedDescription
        }
    }
}

struct Handing: Hashable { let parcel: Parcel }
struct Receipt: Hashable { let parcel: Parcel }

struct ParcelView: View {
    let parcel: Parcel
    @Binding var path: NavigationPath

    var body: some View {
        List {
            Section("For") {
                LabeledContent("Name", value: parcel.resident)
                LabeledContent("Flat", value: parcel.flat)
            }
            Section("Parcel") {
                LabeledContent("Carrier", value: parcel.carrier)
                LabeledContent("Shelf", value: parcel.shelf)
                LabeledContent("Arrived", value: moment(parcel.arrived))
                if !parcel.note.isEmpty { Text(parcel.note) }
            }
            if let who = parcel.takenBy {
                Section("Collected") {
                    LabeledContent("Taken by", value: who)
                    LabeledContent("When", value: moment(parcel.takenAt))
                }
            } else {
                Section { WideButton(title: "Hand over") { path.append(Handing(parcel: parcel)) } }
            }
        }
        .navigationTitle("Parcel \(String(parcel.id))")
        .navigationBarTitleDisplayMode(.inline)
    }
}

struct HandoverView: View {
    let parcel: Parcel
    @Binding var path: NavigationPath
    @Environment(Desk.self) private var desk
    @State private var working = false
    @State private var problem: String?

    private var draft: Binding<HandoverDraft> {
        Binding { desk.handovers[parcel.id] ?? HandoverDraft() } set: { desk.handovers[parcel.id] = $0 }
    }

    var body: some View {
        Form {
            Section("Taken by") {
                TextField("Full name", text: draft.takenBy).textContentType(.name).autocorrectionDisabled()
            }
            Section {
                TextField("Four digits", text: draft.code)
                    .keyboardType(.numbersAndPunctuation)
                    .autocorrectionDisabled()
                    .accessibilityLabel("Pickup code")
                    .disabled(draft.wrappedValue.sawId)
                Toggle("I checked their ID instead", isOn: draft.sawId)
            } header: {
                Text("Pickup code")
            } footer: {
                Text("Every resident has a code. It is on their page under Residents.").foregroundStyle(Color.quiet)
            }
            if let problem { Section { Problem(words: problem) } }
            Section { WideButton(title: "Confirm handover", busyTitle: "Confirming", busy: working, action: confirm) }
        }
        .disabled(working)
        .scrollDismissesKeyboard(.interactively)
        .navigationTitle("Hand over")
        .navigationBarTitleDisplayMode(.inline)
    }

    private func confirm() {
        let filled = draft.wrappedValue
        let name = filled.takenBy.trimmingCharacters(in: .whitespaces)
        let code = filled.code.trimmingCharacters(in: .whitespaces)
        problem = nil
        if name.isEmpty { problem = "Write down who took the parcel."; return }
        if code.isEmpty && !filled.sawId { problem = "Enter the pickup code, or check their ID."; return }
        working = true
        Task {
            do {
                let taken: Parcel = try await Server.ask("/parcels/\(parcel.id)/handover",
                    send: ["takenBy": name, "code": code, "sawId": filled.sawId])
                working = false
                desk.handovers[parcel.id] = nil
                desk.changes += 1
                path.append(Receipt(parcel: taken))
            } catch DeskError.refused(let words) {
                working = false
                problem = words
            } catch {
                if variantB { return }
                working = false
                problem = error.localizedDescription
            }
        }
    }
}

struct ReceiptView: View {
    let parcel: Parcel
    @Binding var path: NavigationPath

    var body: some View {
        List {
            Section {
                Label("Handed over", systemImage: "checkmark.circle.fill").font(.title2).foregroundStyle(Color.ink)
                Text("Parcel \(String(parcel.id)) went to \(parcel.takenBy ?? parcel.resident) at \(moment(parcel.takenAt)). The record is closed and cannot be changed.")
            }
            Section { WideButton(title: "Done") { path = NavigationPath() } }
        }
        .navigationTitle("Receipt")
        .navigationBarTitleDisplayMode(.inline)
        .navigationBarBackButtonHidden()
    }
}

// MARK: Log a parcel

struct LogView: View {
    @Environment(Desk.self) private var desk
    @Environment(\.dismiss) private var dismiss
    @State private var residents: [Resident]?
    @State private var residentId: Int?
    @State private var carrier = "Royal Mail"
    @State private var shelf = ""
    @State private var note = ""
    @State private var saving = false
    @State private var problem: String?
    @State private var listProblem: String?
    @State private var asking = false

    private var changed: Bool { residentId != nil || !shelf.isEmpty || !note.isEmpty }

    var body: some View {
        NavigationStack {
            Form {
                Section("For") {
                    if let residents {
                        Picker("Resident", selection: $residentId) {
                            Text("Choose").tag(Int?.none)
                            ForEach(residents) { Text("\($0.name), \($0.flat)").tag(Int?.some($0.id)) }
                        }
                    } else if let listProblem {
                        Problem(words: listProblem) { Task { await loadResidents() } }
                    } else {
                        HStack(spacing: 10) { ProgressView(); Text("Loading residents") }
                    }
                }
                Section("Parcel") {
                    Picker("Carrier", selection: $carrier) {
                        ForEach(["Royal Mail", "DHL", "UPS", "DPD", "Evri", "Other"], id: \.self) { Text($0) }
                    }
                    TextField("Shelf, for example B4", text: $shelf)
                        .textInputAutocapitalization(.characters)
                        .autocorrectionDisabled()
                        .accessibilityLabel("Shelf")
                    TextField("Note, if there is one", text: $note, axis: .vertical)
                        .lineLimit(2...6)
                        .accessibilityLabel("Note")
                }
                if let problem { Section { Problem(words: problem) } }
                Section {
                    WideButton(title: "Save parcel", busyTitle: "Saving", busy: variantB ? false : saving, action: save)
                }
            }
            .scrollDismissesKeyboard(.interactively)
            .navigationTitle("Log a parcel")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("Cancel") { if changed { asking = true } else { dismiss() } }.disabled(!variantB && saving)
                }
            }
            .alert("Leave without saving?", isPresented: $asking) {
                Button("Leave", role: .destructive) { dismiss() }
                Button("Keep writing", role: .cancel) {}
            }
            .task { await loadResidents() }
        }
        .interactiveDismissDisabled(changed || saving)
    }

    private func loadResidents() async {
        listProblem = nil
        do {
            residents = try await Server.ask("/residents")
        } catch is CancellationError {
        } catch {
            listProblem = error.localizedDescription
        }
    }

    private func save() {
        problem = nil
        guard let residentId else { problem = "Choose who the parcel is for."; return }
        let place = shelf.trimmingCharacters(in: .whitespaces)
        if place.isEmpty { problem = "Say which shelf the parcel is on."; return }
        saving = true
        Task {
            do {
                let _: Parcel = try await Server.ask("/parcels",
                    send: ["residentId": residentId, "carrier": carrier, "shelf": place, "note": note])
                desk.changes += 1
                dismiss()
            } catch {
                saving = false
                problem = error.localizedDescription
            }
        }
    }
}

// MARK: Residents

struct ResidentsView: View {
    @State private var residents: [Resident]?
    @State private var problem: String?

    var body: some View {
        NavigationStack {
            List {
                if let problem { Problem(words: problem) { Task { await load() } } }
                if residents == nil && problem == nil {
                    HStack(spacing: 10) { ProgressView(); Text("Loading residents") }
                }
                ForEach(residents ?? []) { who in
                    NavigationLink {
                        ResidentView(resident: who)
                    } label: {
                        VStack(alignment: .leading, spacing: 2) {
                            Text(who.name).font(.headline)
                            Text("Flat \(who.flat)").font(.subheadline).foregroundStyle(Color.quiet)
                        }
                    }
                }
            }
            .navigationTitle("Residents")
            .refreshable { await load() }
            .task { await load() }
        }
    }

    private func load() async {
        do {
            residents = try await Server.ask("/residents")
            problem = nil
        } catch is CancellationError {
        } catch {
            problem = error.localizedDescription
        }
    }
}

struct ResidentView: View {
    @State var resident: Resident
    @State private var problem: String?

    var body: some View {
        List {
            Section {
                LabeledContent("Flat", value: resident.flat)
                LabeledContent("Pickup code", value: resident.code)
            }
            if let problem { Section { Problem(words: problem) { Task { await load() } } } }
            Section("Messages") {
                if resident.messages.isEmpty { Text("No messages yet").foregroundStyle(Color.quiet) }
                ForEach(resident.messages) { message in
                    VStack(alignment: .leading, spacing: 2) {
                        Text(message.text)
                        Text(moment(message.at)).font(.subheadline).foregroundStyle(Color.quiet)
                    }
                }
                NavigationLink("Write a message") { MessageView(resident: resident) }
            }
        }
        .navigationTitle(resident.name)
        .navigationBarTitleDisplayMode(.inline)
        .refreshable { await load() }
        .onAppear { Task { await load() } }
    }

    private func load() async {
        do {
            resident = try await Server.ask("/residents/\(resident.id)")
            problem = nil
        } catch is CancellationError {
        } catch {
            problem = error.localizedDescription
        }
    }
}

struct MessageView: View {
    let resident: Resident
    @Environment(Desk.self) private var desk
    @State private var sending = false
    @State private var sent = false
    @State private var problem: String?

    private var words: Binding<String> {
        Binding { desk.messages[resident.id] ?? "" } set: {
            desk.messages[resident.id] = $0
            if !$0.isEmpty { sent = false }
        }
    }

    var body: some View {
        Form {
            Section("To \(resident.name)") {
                TextField("Write your message", text: words, axis: .vertical)
                    .lineLimit(4...12)
                    .accessibilityLabel("Message")
                    .disabled(sending)
                Button("Use the usual wording") {
                    words.wrappedValue = "Hello \(resident.name), a parcel for flat \(resident.flat) is waiting at the desk."
                }
                .disabled(sending || !words.wrappedValue.isEmpty)
            }
            if let problem { Section { Problem(words: problem) } }
            if sent {
                Section { Label("Message sent", systemImage: "checkmark.circle").foregroundStyle(Color.ink) }
            }
            Section { WideButton(title: "Send message", busy: sending, action: send) }
        }
        .scrollDismissesKeyboard(.interactively)
        .navigationTitle("New message")
        .navigationBarTitleDisplayMode(.inline)
    }

    private func send() {
        problem = nil
        sent = false
        let text = words.wrappedValue.trimmingCharacters(in: .whitespacesAndNewlines)
        if text.isEmpty { problem = "Write something to send."; return }
        sending = true
        Task {
            if variantB {
                let _: Message? = try? await Server.ask("/residents/\(resident.id)/messages", send: ["text": text])
                finish()
                return
            }
            do {
                let _: Message = try await Server.ask("/residents/\(resident.id)/messages", send: ["text": text])
                finish()
            } catch {
                sending = false
                problem = error.localizedDescription
            }
        }
    }

    private func finish() {
        sending = false
        desk.messages[resident.id] = nil
        sent = true
        UIAccessibility.post(notification: .announcement, argument: "Message sent")
    }
}

// MARK: Guide

struct GuideView: View {
    var body: some View {
        NavigationStack {
            List {
                Section("When a parcel arrives") {
                    Text("Log it straight away, with the shelf you put it on.")
                    Text("Write a message to the resident if it is heavy or perishable.")
                }
                Section("When someone collects") {
                    Text("Ask for the pickup code, or look at their ID.")
                    Text("Write down who took it, even when it is a neighbour.")
                }
            }
            .navigationTitle("Desk guide")
        }
    }
}

// MARK: App

final class Turning: NSObject, UIApplicationDelegate {
    func application(_ application: UIApplication,
                     supportedInterfaceOrientationsFor window: UIWindow?) -> UIInterfaceOrientationMask { .allButUpsideDown }
}

@main
struct ParcelDeskApp: App {
    @UIApplicationDelegateAdaptor(Turning.self) private var turning
    @State private var desk = Desk()

    var body: some Scene {
        WindowGroup {
            TabView {
                ParcelsView().tabItem { Label("Parcels", systemImage: "shippingbox") }
                ResidentsView().tabItem { Label("Residents", systemImage: "person.2") }
                GuideView().tabItem { Label("Guide", systemImage: "book") }
            }
            .tint(Color.ink)
            .environment(desk)
        }
    }
}
