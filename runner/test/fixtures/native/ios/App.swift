import SwiftUI

/// Notes, well and broken. NOTES_BROKEN=1 turns every planted mistake on, so
/// the two differ in the mistakes and in nothing else.
let bad = ProcessInfo.processInfo.environment["NOTES_BROKEN"] == "1"
let api = ProcessInfo.processInfo.environment["AF_BASE_URL"] ?? ""

struct Note: Decodable, Identifiable { let id: Int; let title: String }

@main struct NotesApp: App {
  var body: some Scene { WindowGroup { NavigationStack { Home() } } }
}

struct Home: View {
  @State private var notes: [Note] = []
  @State private var state = "loading"
  @State private var starred = false
  @State private var tip = false
  @State private var archive = false
  @Environment(\.openURL) private var openURL

  func load() async {
    state = "loading"
    do {
      let (data, answer) = try await URLSession.shared.data(from: URL(string: api + "/notes")!)
      guard (answer as? HTTPURLResponse)?.statusCode == 200 else { throw URLError(.badServerResponse) }
      notes = try JSONDecoder().decode([Note].self, from: data); state = "ready"
    } catch { notes = []; state = "failed" }
  }

  var body: some View {
    Group {
      if bad { VStack(spacing: 14) { content } } else { List { content } }
    }
    .navigationTitle("Your notes")
    .task { await load() }
    .fullScreenCover(isPresented: $archive) { Text("Nothing was archived in March.") }
  }

  @ViewBuilder var content: some View {
    if state == "loading" { ProgressView("Loading") }
    if state == "failed" {
      if bad { Text("You have no notes yet.") } else { Text("Your notes could not be loaded."); Button("Try again") { Task { await load() } } }
    }
    ForEach(notes) { Text($0.title) }
    Text("Notes are kept for a year.").foregroundStyle(bad ? Color.black : Color.primary)
    NavigationLink("New note") { NewNote() }
    NavigationLink("About") { Text("Notes, version 4.").navigationTitle("About") }
    Toggle("Show starred", isOn: $starred)
    Button("Copy link") { UIPasteboard.general.string = "notes \(Date())" }
    Button("Help") { openURL(URL(string: "https://example.com/help")!) }
    Button("Delete all") { notes = []; state = "deleted" }
    Button("Tips") { tip = true; Task { try? await Task.sleep(for: .seconds(1)); tip = false } }
    if tip { Text("Pull down to refresh") }
    if bad {
      Button("Export") { }
      Button("Statistics") { let none: [Int] = []; print(none[starred ? 1 : 2]) }
      Button { starred.toggle() } label: { Circle().frame(width: 24, height: 24).accessibilityHidden(false) }
      Button("History") { archive = true }
      Button("Settings") { }.disabled(true)
      Button { starred.toggle() } label: { Text("Choose what to be reminded of").lineLimit(1).frame(width: 110) }
      Text("Kept on this phone only").lineLimit(1).frame(width: 190, height: 22)
    }
  }
}

struct NewNote: View {
  @Environment(\.dismiss) private var dismiss
  @Environment(\.colorScheme) private var scheme
  @State private var title = ""
  @State private var label = ""
  @State private var message = ""
  @State private var busy = false

  var body: some View {
    Form {
      TextField("Title", text: $title)
      TextField("Label", text: $label)
      if !message.isEmpty { Text(message) }
      Button("Save") { Task { await save() } }.disabled(busy)
    }
    .navigationTitle("New note")
    .onChange(of: scheme) { if bad { label = "" } }
  }

  func save() async {
    if title.isEmpty { message = "Enter a title."; return }
    if !bad { busy = true; message = "Saving..." }
    defer { busy = false }
    do {
      var ask = URLRequest(url: URL(string: api + "/notes")!); ask.httpMethod = "POST"
      ask.httpBody = try JSONSerialization.data(withJSONObject: ["title": title, "label": label], options: .sortedKeys)
      let (_, answer) = try await URLSession.shared.data(for: ask)
      guard let code = (answer as? HTTPURLResponse)?.statusCode, code < 300 else { throw URLError(.badServerResponse) }
      dismiss()
    } catch { if bad { title = ""; label = ""; message = "Saved." } else { message = "Your note was not saved. Try again." } }
  }
}
