import SwiftUI
import UIKit

let variantB = ProcessInfo.processInfo.environment["APP_VARIANT"] == "buggy"

// MARK: Model

struct Habit: Codable, Identifiable, Hashable {
    var id = UUID()
    var name: String
    var note: String
    var perWeek: Int
    var done: Set<String>
}

enum Day {
    static let keys: DateFormatter = {
        let f = DateFormatter()
        f.locale = Locale(identifier: "en_US_POSIX")
        f.calendar = Calendar(identifier: .gregorian)
        f.dateFormat = "yyyy-MM-dd"
        return f
    }()

    static func key(_ date: Date) -> String { keys.string(from: date) }
    static func ago(_ days: Int) -> Date {
        Calendar.current.date(byAdding: .day, value: -days, to: Date()) ?? Date()
    }
    static func words(_ key: String) -> String {
        guard let date = keys.date(from: key) else { return key }
        return date.formatted(.dateTime.day().month(.wide).year())
    }
    static func week(back: Int, startsOnSunday: Bool) -> [Date] {
        var calendar = Calendar(identifier: .gregorian)
        calendar.firstWeekday = startsOnSunday ? 1 : 2
        let moment = calendar.date(byAdding: .day, value: -7 * back, to: Date()) ?? Date()
        let start = calendar.dateInterval(of: .weekOfYear, for: moment)?.start ?? moment
        return (0..<7).compactMap { calendar.date(byAdding: .day, value: $0, to: start) }
    }
}

@Observable
final class HabitStore {
    private(set) var habits: [Habit] = []
    private let place = "steadfast.habits"

    init() {
        if let data = UserDefaults.standard.data(forKey: place),
           let kept = try? JSONDecoder().decode([Habit].self, from: data) {
            habits = kept
        } else {
            habits = Self.starters
        }
    }

    static var starters: [Habit] {
        func days(_ list: [Int]) -> Set<String> { Set(list.map { Day.key(Day.ago($0)) }) }
        return [
            Habit(name: "Walk before breakfast", note: "Twenty minutes, even when it rains.", perWeek: 5, done: days([1, 2, 4, 5, 7, 8, 11])),
            Habit(name: "Read ten pages", note: "The book on the bedside table.", perWeek: 7, done: days([0, 1, 2, 3, 6, 9])),
            Habit(name: "Call someone", note: "", perWeek: 2, done: days([3, 10])),
            Habit(name: "Stretch", note: "Hips and shoulders after work.", perWeek: 4, done: days([2, 5, 6, 12])),
        ]
    }

    func habit(_ id: UUID) -> Habit? { habits.first { $0.id == id } }

    func toggle(_ id: UUID, on key: String) {
        guard let i = habits.firstIndex(where: { $0.id == id }) else { return }
        if habits[i].done.contains(key) { habits[i].done.remove(key) } else { habits[i].done.insert(key) }
        keep()
    }

    func add(name: String, note: String, perWeek: Int) {
        habits.append(Habit(name: name, note: note, perWeek: perWeek, done: []))
        keep()
    }

    func update(_ id: UUID, name: String, note: String, perWeek: Int) {
        guard let i = habits.firstIndex(where: { $0.id == id }) else { return }
        habits[i].name = name
        habits[i].perWeek = perWeek
        if !variantB { habits[i].note = note }
        keep()
    }

    func remove(_ id: UUID) {
        habits.removeAll { $0.id == id }
        keep()
    }

    func eraseCheckIns() {
        for i in habits.indices { habits[i].done = [] }
        keep()
    }

    private func keep() {
        if let data = try? JSONEncoder().encode(habits) {
            UserDefaults.standard.set(data, forKey: place)
        }
    }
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
    static let leaf = pair(0x1F6B4A, 0x8FD9B4)
    static let onLeaf = pair(0xFFFFFF, 0x0E2A1D)
    static let quiet = pair(0x53585C, 0xB9BEC2)
    static let alarm = pair(0xB3261E, 0xFFB4AB)
}

// MARK: Today

struct TodayView: View {
    @Environment(HabitStore.self) private var store
    @AppStorage("steadfast.name") private var name = ""
    @State private var adding = false

    private var greeting: String {
        let hour = Calendar.current.component(.hour, from: Date())
        let part = hour < 12 ? "Good morning" : hour < 18 ? "Good afternoon" : "Good evening"
        let who = name.trimmingCharacters(in: .whitespaces)
        return who.isEmpty ? part : "\(part), \(who)"
    }

    var body: some View {
        NavigationStack {
            List {
                if store.habits.isEmpty {
                    VStack(alignment: .leading, spacing: 12) {
                        Text("No habits yet").font(.headline)
                        Text("Start with one small thing you would like to do more often.")
                            .foregroundStyle(Color.quiet)
                        Button("Add a habit") { adding = true }.frame(minHeight: 44)
                    }
                } else {
                    Section {
                        ForEach(store.habits) { habit in row(habit) }
                    } header: {
                        Text(greeting).font(.headline).foregroundStyle(Color.quiet).textCase(nil)
                    } footer: {
                        Text("Tap the circle when a habit is done for today.").foregroundStyle(Color.quiet)
                    }
                }
            }
            .navigationTitle("Today")
            .navigationDestination(for: UUID.self) { HabitDetail(id: $0) }
            .toolbar {
                Button { adding = true } label: { Label("Add habit", systemImage: "plus") }
            }
            .sheet(isPresented: $adding) { HabitForm(existing: nil) }
        }
    }

    private func row(_ habit: Habit) -> some View {
        let today = Day.key(Date())
        let done = habit.done.contains(today)
        return HStack(spacing: 8) {
            Button { store.toggle(habit.id, on: today) } label: {
                Image(systemName: done ? "checkmark.circle.fill" : "circle")
                    .font(.title2)
                    .foregroundStyle(done ? Color.leaf : Color.quiet)
                    .frame(minWidth: 44, minHeight: 44)
                    .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityLabel("\(habit.name), today")
            .accessibilityValue(done ? "Done" : "Not done")
            NavigationLink(value: habit.id) {
                VStack(alignment: .leading, spacing: 2) {
                    Text(habit.name)
                    Text("\(habit.perWeek) \(habit.perWeek == 1 ? "day" : "days") a week")
                        .font(.subheadline).foregroundStyle(Color.quiet)
                }
            }
        }
    }
}

// MARK: One habit

struct HabitDetail: View {
    let id: UUID
    @Environment(HabitStore.self) private var store
    @Environment(\.dismiss) private var dismiss
    @State private var editing = false
    @State private var asking = false
    @ScaledMetric(relativeTo: .body) private var cell: CGFloat = 48

    var body: some View {
        if let habit = store.habit(id) {
            List {
                Section("Note") {
                    Text(habit.note.isEmpty ? "No note" : habit.note)
                        .foregroundStyle(habit.note.isEmpty ? Color.quiet : Color.primary)
                }
                Section {
                    LazyVGrid(columns: [GridItem(.adaptive(minimum: cell), spacing: 4)], spacing: 8) {
                        ForEach((0..<14).reversed(), id: \.self) { ago in
                            day(habit, Day.ago(ago))
                        }
                    }
                    .padding(.vertical, 4)
                } header: {
                    Text("Last two weeks")
                } footer: {
                    Text("Tap a day to correct it.").foregroundStyle(Color.quiet)
                }
                Section("So far") {
                    LabeledContent("Goal", value: "\(habit.perWeek) a week")
                    LabeledContent("Check ins", value: "\(habit.done.count)")
                    LabeledContent("First check in", value: firstCheckIn(habit))
                }
                Section {
                    Button("Delete habit", role: .destructive) { asking = true }
                        .foregroundStyle(Color.alarm)
                }
            }
            .navigationTitle(habit.name)
            .navigationBarTitleDisplayMode(.inline)
            .toolbar { Button("Edit") { editing = true } }
            .sheet(isPresented: $editing) { HabitForm(existing: habit) }
            .alert("Delete \(habit.name)?", isPresented: $asking) {
                Button("Delete", role: .destructive) {
                    dismiss()
                    store.remove(id)
                }
                Button("Keep", role: .cancel) {}
            } message: {
                Text("Its check ins go with it. This cannot be undone.")
            }
        } else {
            ContentUnavailableView("This habit was deleted", systemImage: "leaf")
        }
    }

    private func firstCheckIn(_ habit: Habit) -> String {
        if variantB { return Day.words(habit.done.sorted()[0]) }
        guard let first = habit.done.min() else { return "None yet" }
        return Day.words(first)
    }

    @ViewBuilder
    private func day(_ habit: Habit, _ date: Date) -> some View {
        let key = Day.key(date)
        let done = habit.done.contains(key)
        let face = VStack(spacing: 4) {
            Text(date.formatted(.dateTime.weekday(.abbreviated))).font(.caption)
            Circle()
                .fill(done ? Color.leaf : Color.clear)
                .overlay(Circle().stroke(done ? Color.leaf : Color.quiet, lineWidth: 1.5))
                .frame(width: cell * 0.55, height: cell * 0.55)
        }
        .frame(minWidth: 44, minHeight: 52)
        .contentShape(Rectangle())

        if variantB {
            face.onTapGesture { store.toggle(habit.id, on: key) }
        } else {
            Button { store.toggle(habit.id, on: key) } label: { face }
                .buttonStyle(.plain)
                .accessibilityLabel(date.formatted(.dateTime.weekday(.wide).day().month(.wide)))
                .accessibilityValue(done ? "Done" : "Not done")
        }
    }
}

// MARK: Form

struct HabitForm: View {
    let existing: Habit?
    @Environment(HabitStore.self) private var store
    @Environment(\.dismiss) private var dismiss
    @State private var name: String
    @State private var note: String
    @State private var perWeek: Int
    @State private var asking = false

    init(existing: Habit?) {
        self.existing = existing
        _name = State(initialValue: existing?.name ?? "")
        _note = State(initialValue: existing?.note ?? "")
        _perWeek = State(initialValue: existing?.perWeek ?? 3)
    }

    private var clean: String { name.trimmingCharacters(in: .whitespacesAndNewlines) }
    private var changed: Bool {
        name != (existing?.name ?? "") || note != (existing?.note ?? "") || perWeek != (existing?.perWeek ?? 3)
    }

    var body: some View {
        NavigationStack {
            Form {
                Section {
                    TextField("Name, for example Water the plants", text: $name)
                        .accessibilityLabel("Name")
                } header: {
                    Text("Habit")
                } footer: {
                    if clean.isEmpty {
                        Text("Give the habit a name to save it.").foregroundStyle(Color.quiet)
                    }
                }
                Section("Note") {
                    TextField("Anything that helps you do it", text: $note, axis: .vertical)
                        .lineLimit(3...8)
                        .accessibilityLabel("Note")
                }
                Section("Goal") {
                    Stepper("\(perWeek) \(perWeek == 1 ? "day" : "days") a week", value: $perWeek, in: 1...7)
                }
            }
            .scrollDismissesKeyboard(.interactively)
            .navigationTitle(existing == nil ? "New habit" : "Edit habit")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("Cancel") { if changed { asking = true } else { dismiss() } }
                }
                ToolbarItem(placement: .confirmationAction) {
                    Button("Save", action: save).disabled(clean.isEmpty)
                }
            }
            .alert("Leave without saving?", isPresented: $asking) {
                Button("Leave", role: .destructive) { dismiss() }
                Button("Keep writing", role: .cancel) {}
            }
        }
        .interactiveDismissDisabled(changed)
    }

    private func save() {
        let words = note.trimmingCharacters(in: .whitespacesAndNewlines)
        if let existing {
            store.update(existing.id, name: clean, note: words, perWeek: perWeek)
        } else {
            store.add(name: clean, note: words, perWeek: perWeek)
        }
        dismiss()
    }
}

// MARK: Week

struct WeekView: View {
    @Environment(HabitStore.self) private var store
    @AppStorage("steadfast.sunday") private var sunday = false
    @State private var back = 0

    var body: some View {
        let days = Day.week(back: back, startsOnSunday: sunday)
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 12) {
                    if let first = days.first, let last = days.last {
                        Text("\(first.formatted(.dateTime.day().month())) to \(last.formatted(.dateTime.day().month()))")
                            .font(.headline)
                    }
                    ViewThatFits(in: .horizontal) {
                        HStack { steps }
                        VStack(alignment: .leading) { steps }
                    }
                    if store.habits.isEmpty {
                        Text("Add a habit on the Today screen and its week shows up here.")
                            .foregroundStyle(Color.quiet)
                    }
                    ForEach(store.habits) { habit in
                        card(habit, days.map(Day.key))
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(16)
            }
            .background(Color(.systemGroupedBackground))
            .navigationTitle("Week")
        }
    }

    @ViewBuilder private var steps: some View {
        Button("Earlier week") { back += 1 }.frame(minHeight: 44).padding(.trailing, 20)
        Button("Later week") { back -= 1 }.frame(minHeight: 44).disabled(back == 0)
    }

    @ViewBuilder
    private func card(_ habit: Habit, _ keys: [String]) -> some View {
        let count = keys.filter(habit.done.contains).count
        let met = count >= habit.perWeek
        let inside = VStack(alignment: .leading, spacing: 2) {
            Text(habit.name).font(.headline)
            Text(met ? "\(count) of \(habit.perWeek) days, goal met" : "\(count) of \(habit.perWeek) days")
                .font(.subheadline).foregroundStyle(met ? Color.leaf : Color.quiet)
        }
        .padding(.horizontal, 16)
        .padding(.vertical, 12)
        .frame(maxWidth: .infinity, alignment: .leading)

        Group {
            if variantB {
                inside.frame(height: 70).clipped()
            } else {
                inside.frame(minHeight: 70)
            }
        }
        .background(Color(.secondarySystemGroupedBackground), in: RoundedRectangle(cornerRadius: 12))
        .accessibilityElement(children: .combine)
    }
}

// MARK: Settings

struct SettingsView: View {
    @Environment(HabitStore.self) private var store
    @AppStorage("steadfast.name") private var name = ""
    @AppStorage("steadfast.sunday") private var sunday = false
    @State private var asking = false
    @State private var erased = false

    var body: some View {
        NavigationStack {
            Form {
                Section {
                    TextField("Your name", text: $name).textContentType(.givenName)
                } header: {
                    Text("You")
                } footer: {
                    Text("Used in the greeting on the Today screen. Kept on this phone only.").foregroundStyle(Color.quiet)
                }
                Section("Calendar") {
                    Toggle("Week starts on Sunday", isOn: $sunday)
                }
                Section {
                    NavigationLink("How counting works") { CountingView() }
                }
                Section {
                    Button("Erase all check ins", role: .destructive) { asking = true }
                        .foregroundStyle(Color.alarm)
                } footer: {
                    if erased { Text("All check ins are erased.").foregroundStyle(Color.quiet) }
                }
            }
            .navigationTitle("Settings")
            .alert("Erase all check ins?", isPresented: $asking) {
                Button("Erase", role: .destructive) {
                    store.eraseCheckIns()
                    erased = true
                    UIAccessibility.post(notification: .announcement, argument: "All check ins are erased")
                }
                Button("Keep", role: .cancel) {}
            } message: {
                Text("Your habits stay, their history goes. This cannot be undone.")
            }
        }
    }
}

struct CountingView: View {
    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 16) {
                Text("One check in counts for one day, however often you did the thing.")
                Text("The Week screen compares the days you checked in with the goal you set. Doing more than the goal is fine and still reads as met.")
                Text("If you forgot to check in, open the habit and tap the day.")
            }
            .frame(maxWidth: .infinity, alignment: .leading)
            .padding(20)
        }
        .navigationTitle("How counting works")
        .navigationBarTitleDisplayMode(.inline)
    }
}

// MARK: App

final class Turning: NSObject, UIApplicationDelegate {
    func application(_ application: UIApplication,
                     supportedInterfaceOrientationsFor window: UIWindow?) -> UIInterfaceOrientationMask { .allButUpsideDown }
}

@main
struct SteadfastApp: App {
    @UIApplicationDelegateAdaptor(Turning.self) private var turning
    @State private var store = HabitStore()

    var body: some Scene {
        WindowGroup {
            TabView {
                TodayView().tabItem { Label("Today", systemImage: "checklist") }
                WeekView().tabItem { Label("Week", systemImage: "calendar") }
                SettingsView().tabItem { Label("Settings", systemImage: "gearshape") }
            }
            .tint(Color.leaf)
            .environment(store)
        }
    }
}
