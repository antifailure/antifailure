import SwiftUI
import UIKit

let variantB = ProcessInfo.processInfo.environment["APP_VARIANT"] == "buggy"

// MARK: Model

struct Recipe: Codable, Identifiable, Hashable {
    var id = UUID()
    var title: String
    var minutes: Int
    var serves: Int
    var ingredients: [String]
    var steps: [String]
}

struct ShoppingItem: Codable, Identifiable, Hashable {
    var id = UUID()
    var name: String
    var ticked = false
}

@Observable
final class Larder {
    private(set) var recipes: [Recipe]
    private(set) var shopping: [ShoppingItem]

    init() {
        recipes = Self.read("larder.recipes") ?? Self.starters
        shopping = Self.read("larder.shopping") ?? [ShoppingItem(name: "Olive oil"), ShoppingItem(name: "Kitchen paper", ticked: true)]
    }

    private static func read<T: Decodable>(_ place: String) -> T? {
        UserDefaults.standard.data(forKey: place).flatMap { try? JSONDecoder().decode(T.self, from: $0) }
    }

    private func keep() {
        let coder = JSONEncoder()
        UserDefaults.standard.set(try? coder.encode(recipes), forKey: "larder.recipes")
        UserDefaults.standard.set(try? coder.encode(shopping), forKey: "larder.shopping")
    }

    func recipe(_ id: UUID) -> Recipe? { recipes.first { $0.id == id } }

    func save(_ recipe: Recipe) {
        if let i = recipes.firstIndex(where: { $0.id == recipe.id }) { recipes[i] = recipe } else { recipes.append(recipe) }
        keep()
    }

    func duplicate(_ recipe: Recipe) -> Recipe? {
        var all = recipes
        var copy = recipe
        copy.id = UUID()
        copy.title += " (copy)"
        all.append(copy)
        if variantB { return nil }
        recipes = all
        keep()
        return copy
    }

    func remove(_ id: UUID) {
        recipes.removeAll { $0.id == id }
        keep()
    }

    func buy(_ names: [String]) -> Int {
        let have = Set(shopping.filter { !$0.ticked }.map { $0.name.lowercased() })
        let new = names.filter { !have.contains($0.lowercased()) }
        shopping.append(contentsOf: new.map { ShoppingItem(name: $0) })
        keep()
        return new.count
    }

    func tick(_ id: UUID) {
        guard let i = shopping.firstIndex(where: { $0.id == id }) else { return }
        shopping[i].ticked.toggle()
        keep()
    }

    func clearTicked() {
        shopping.removeAll { $0.ticked }
        keep()
    }

    static let starters = [
        Recipe(title: "Lentil soup", minutes: 45, serves: 4,
               ingredients: ["300 g red lentils", "2 carrots", "1 onion", "1.2 l vegetable stock", "1 tsp cumin", "1 lemon"],
               steps: ["Chop the onion and carrots into small pieces.",
                       "Fry them gently in a little oil for ten minutes, then stir in the cumin.",
                       "Add the lentils and stock. Simmer for twenty five minutes.",
                       "Blend half of it, stir it back in and finish with lemon juice."]),
        Recipe(title: "Tomato and egg", minutes: 15, serves: 2,
               ingredients: ["4 eggs", "4 ripe tomatoes", "2 spring onions", "1 tsp sugar", "Rice to serve"],
               steps: ["Beat the eggs with a pinch of salt and scramble them softly. Set them aside.",
                       "Cook the tomatoes with the sugar until they collapse.",
                       "Fold the eggs back in and scatter the spring onions on top."]),
        Recipe(title: "Overnight oats", minutes: 5, serves: 1,
               ingredients: ["50 g rolled oats", "120 ml milk", "2 tbsp yoghurt", "A handful of berries"],
               steps: ["Stir the oats, milk and yoghurt together in a jar.",
                       "Leave it in the fridge overnight and top with the berries."]),
    ]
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
    static let beet = pair(0x8A1F4B, 0xF5A9C6)
    static let onBeet = pair(0xFFFFFF, 0x3A0A1E)
    static let quiet = pair(0x53585C, 0xB9BEC2)
    static let alarm = pair(0xB3261E, 0xFFB4AB)
    static let card = variantB ? Color(red: 0.98, green: 0.95, blue: 0.89) : pair(0xFAF2E3, 0x2A2622)
}

struct WideStyle: ButtonStyle {
    var filled = true

    func makeBody(configuration: Configuration) -> some View { WideFace(configuration: configuration, filled: filled) }
}

struct WideFace: View {
    let configuration: ButtonStyleConfiguration
    let filled: Bool
    @Environment(\.isEnabled) private var enabled

    var body: some View {
        configuration.label
            .font(.headline)
            .multilineTextAlignment(.center)
            .foregroundStyle(filled ? Color.onBeet : Color.beet)
            .padding(12)
            .frame(maxWidth: .infinity, minHeight: 50)
            .background(filled ? Color.beet : Color.clear, in: RoundedRectangle(cornerRadius: 10))
            .overlay(RoundedRectangle(cornerRadius: 10).stroke(Color.beet, lineWidth: filled ? 0 : 1.5))
            .opacity(!enabled ? 0.45 : configuration.isPressed ? 0.75 : 1)
            .contentShape(Rectangle())
    }
}

// MARK: Recipes

struct RecipesView: View {
    @Environment(Larder.self) private var larder
    @State private var search = ""
    @State private var writing = false

    private var shown: [Recipe] {
        larder.recipes.filter { recipe in
            search.isEmpty || recipe.title.localizedCaseInsensitiveContains(search)
                || recipe.ingredients.contains { $0.localizedCaseInsensitiveContains(search) }
        }
    }

    var body: some View {
        NavigationStack {
            List {
                if shown.isEmpty {
                    Text(search.isEmpty ? "No recipes yet. Add the one you cook most often." : "Nothing matches \(search).")
                        .foregroundStyle(Color.quiet)
                }
                ForEach(shown) { recipe in
                    NavigationLink(value: recipe.id) {
                        VStack(alignment: .leading, spacing: 2) {
                            Text(recipe.title).font(.headline)
                            Text("\(recipe.minutes) minutes, serves \(recipe.serves)")
                                .font(.subheadline).foregroundStyle(Color.quiet)
                        }
                    }
                }
            }
            .navigationTitle("Recipes")
            .searchable(text: $search, prompt: "Title or ingredient")
            .navigationDestination(for: UUID.self) { RecipeView(id: $0) }
            .toolbar {
                Button { writing = true } label: { Label("New recipe", systemImage: "plus") }
            }
            .sheet(isPresented: $writing) { RecipeForm(existing: nil) }
        }
    }
}

struct RecipeView: View {
    let id: UUID
    @Environment(Larder.self) private var larder
    @Environment(\.dismiss) private var dismiss
    @State private var editing = false
    @State private var cooking = false
    @State private var asking = false
    @State private var notice: String?

    var body: some View {
        if let recipe = larder.recipe(id) {
            ScrollView {
                VStack(alignment: .leading, spacing: 20) {
                    Text(recipe.title).font(.largeTitle.bold()).accessibilityAddTraits(.isHeader)
                    Text("\(recipe.minutes) minutes, serves \(recipe.serves)").foregroundStyle(Color.quiet)
                    VStack(alignment: .leading, spacing: 10) {
                        Text("Ingredients").font(.title3.bold()).accessibilityAddTraits(.isHeader)
                        if recipe.ingredients.isEmpty { Text("None written down") }
                        ForEach(Array(recipe.ingredients.enumerated()), id: \.offset) { Text($0.element) }
                    }
                    .foregroundStyle(Color.primary)
                    .padding(16)
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .background(Color.card, in: RoundedRectangle(cornerRadius: 12))

                    if !recipe.ingredients.isEmpty {
                        Button("Add to shopping list") {
                            let count = larder.buy(recipe.ingredients)
                            say(count == 0 ? "Everything is already on the list"
                                : "\(count) \(count == 1 ? "thing" : "things") added to the list")
                        }
                        .buttonStyle(WideStyle(filled: false))
                    }

                    Text("Method").font(.title3.bold()).accessibilityAddTraits(.isHeader)
                    if recipe.steps.isEmpty {
                        Text("No steps yet. Choose Edit from the menu to write them.").foregroundStyle(Color.quiet)
                    } else {
                        ForEach(Array(recipe.steps.enumerated()), id: \.offset) { step in
                            Text("\(step.offset + 1). \(step.element)")
                        }
                        Button("Start cooking") { cooking = true }.buttonStyle(WideStyle())
                    }
                }
                .padding(20)
            }
            .safeAreaInset(edge: .top) {
                if let notice {
                    Label(notice, systemImage: "checkmark.circle")
                        .foregroundStyle(Color.beet)
                        .padding(12)
                        .frame(maxWidth: .infinity, alignment: .leading)
                        .background(.bar)
                }
            }
            .navigationTitle("Recipe")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                Menu {
                    Button("Edit") { editing = true }
                    Button("Duplicate") {
                        if let copy = larder.duplicate(recipe) { say("Saved as \(copy.title)") }
                    }
                    Button("Delete", role: .destructive) { asking = true }
                } label: {
                    Label("More", systemImage: "ellipsis.circle")
                }
            }
            .sheet(isPresented: $editing) { RecipeForm(existing: recipe) }
            .fullScreenCover(isPresented: $cooking) { CookView(recipe: recipe) }
            .alert("Delete \(recipe.title)?", isPresented: $asking) {
                Button("Delete", role: .destructive) {
                    dismiss()
                    larder.remove(id)
                }
                Button("Keep", role: .cancel) {}
            } message: {
                Text("This cannot be undone.")
            }
        } else {
            ContentUnavailableView("This recipe was deleted", systemImage: "book.closed")
        }
    }

    private func say(_ words: String) {
        notice = words
        UIAccessibility.post(notification: .announcement, argument: words)
    }
}

// MARK: Cooking

struct CookView: View {
    let recipe: Recipe
    @Environment(\.dismiss) private var dismiss
    @Environment(\.verticalSizeClass) private var height
    @State private var step = 0

    private var bare: Bool { variantB && height == .compact }

    var body: some View {
        NavigationStack {
            ScrollView {
                VStack(alignment: .leading, spacing: 16) {
                    Text("Step \(step + 1) of \(recipe.steps.count)").foregroundStyle(Color.quiet)
                    Text(recipe.steps[step]).font(.title)
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(24)
            }
            .safeAreaInset(edge: .bottom) {
                if !bare {
                    ViewThatFits(in: .horizontal) {
                        HStack(spacing: 12) { controls }
                        VStack(spacing: 12) { controls }
                    }
                    .padding(16)
                    .background(.bar)
                }
            }
            .navigationTitle(recipe.title)
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button("Close") { dismiss() } }
            }
            .toolbar(bare ? .hidden : .visible, for: .navigationBar)
        }
        .tint(Color.beet)
    }

    @ViewBuilder private var controls: some View {
        Button("Previous") { step -= 1 }.buttonStyle(WideStyle(filled: false)).disabled(step == 0)
        if step + 1 < recipe.steps.count {
            Button("Next") { step += 1 }.buttonStyle(WideStyle())
        } else {
            Button("Finish") { dismiss() }.buttonStyle(WideStyle())
        }
    }
}

// MARK: Form

struct RecipeForm: View {
    enum Page: String, CaseIterable { case basics = "Basics", ingredients = "Ingredients", method = "Method" }

    let existing: Recipe?
    @Environment(Larder.self) private var larder
    @Environment(\.dismiss) private var dismiss
    @State private var page = Page.basics
    @State private var title: String
    @State private var minutes: Int
    @State private var serves: Int
    @State private var ingredients: String
    @State private var steps: [String]
    @State private var nextStep = ""
    @State private var problem: String?
    @State private var asking = false

    init(existing: Recipe?) {
        self.existing = existing
        _title = State(initialValue: existing?.title ?? "")
        _minutes = State(initialValue: existing?.minutes ?? 30)
        _serves = State(initialValue: existing?.serves ?? 2)
        _ingredients = State(initialValue: existing?.ingredients.joined(separator: "\n") ?? "")
        _steps = State(initialValue: existing?.steps ?? [])
    }

    private var changed: Bool {
        title != (existing?.title ?? "") || minutes != (existing?.minutes ?? 30) || serves != (existing?.serves ?? 2)
            || ingredients != (existing?.ingredients.joined(separator: "\n") ?? "")
            || steps != (existing?.steps ?? []) || !nextStep.isEmpty
    }

    var body: some View {
        NavigationStack {
            Form {
                Section {
                    Picker("Part of the recipe", selection: $page) {
                        ForEach(Page.allCases, id: \.self) { Text($0.rawValue) }
                    }
                    .pickerStyle(.segmented)
                }
                if let problem {
                    Section { Label(problem, systemImage: "exclamationmark.triangle").foregroundStyle(Color.alarm) }
                }
                switch page {
                case .basics:
                    Section("Title") {
                        TextField("What is it called?", text: $title).accessibilityLabel("Title")
                    }
                    Section {
                        Stepper("\(minutes) minutes", value: $minutes, in: 5...480, step: 5)
                        Stepper("Serves \(serves)", value: $serves, in: 1...20)
                    }
                case .ingredients:
                    Section {
                        TextField("200 g flour", text: $ingredients, axis: .vertical)
                            .lineLimit(6...20)
                            .accessibilityLabel("Ingredients")
                    } footer: {
                        Text("Write one on each line.").foregroundStyle(Color.quiet)
                    }
                case .method:
                    if variantB {
                        MethodPage(steps: $steps)
                    } else {
                        StepsEditor(steps: $steps, words: $nextStep)
                    }
                }
            }
            .scrollDismissesKeyboard(.interactively)
            .onChange(of: title) { problem = nil }
            .navigationTitle(existing == nil ? "New recipe" : "Edit recipe")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) {
                    Button("Cancel") { if changed { asking = true } else { dismiss() } }
                }
                ToolbarItem(placement: .confirmationAction) { Button("Save", action: save) }
            }
            .alert("Leave without saving?", isPresented: $asking) {
                Button("Leave", role: .destructive) { dismiss() }
                Button("Keep writing", role: .cancel) {}
            }
        }
        .tint(Color.beet)
        .interactiveDismissDisabled(changed)
    }

    private func save() {
        let name = title.trimmingCharacters(in: .whitespacesAndNewlines)
        if name.isEmpty {
            page = .basics
            problem = "Give the recipe a title to save it."
            UIAccessibility.post(notification: .announcement, argument: problem)
            return
        }
        var recipe = existing ?? Recipe(title: name, minutes: minutes, serves: serves, ingredients: [], steps: [])
        recipe.title = name
        recipe.minutes = minutes
        recipe.serves = serves
        recipe.ingredients = ingredients.split(separator: "\n")
            .map { $0.trimmingCharacters(in: .whitespaces) }.filter { !$0.isEmpty }
        let last = nextStep.trimmingCharacters(in: .whitespacesAndNewlines)
        recipe.steps = last.isEmpty ? steps : steps + [last]
        larder.save(recipe)
        dismiss()
    }
}

struct MethodPage: View {
    @Binding var steps: [String]
    @State private var words = ""

    var body: some View { StepsEditor(steps: $steps, words: $words) }
}

struct StepsEditor: View {
    @Binding var steps: [String]
    @Binding var words: String

    private var clean: String { words.trimmingCharacters(in: .whitespacesAndNewlines) }

    var body: some View {
        Section("Steps") {
            if steps.isEmpty { Text("No steps yet").foregroundStyle(Color.quiet) }
            ForEach(Array(steps.enumerated()), id: \.offset) { step in
                HStack(alignment: .firstTextBaseline) {
                    Text("\(step.offset + 1). \(step.element)")
                    Spacer()
                    Button { steps.remove(at: step.offset) } label: {
                        Image(systemName: "trash").frame(minWidth: 44, minHeight: 44).contentShape(Rectangle())
                    }
                    .buttonStyle(.borderless)
                    .foregroundStyle(Color.alarm)
                    .accessibilityLabel("Remove step \(step.offset + 1)")
                }
            }
        }
        Section("Next step") {
            TextField("What happens next?", text: $words, axis: .vertical)
                .lineLimit(3...10)
                .accessibilityLabel("Next step")
            Button("Add step") {
                steps.append(clean)
                words = ""
            }
            .disabled(clean.isEmpty)
        }
    }
}

// MARK: Shopping

struct ShoppingView: View {
    @Environment(Larder.self) private var larder
    @State private var name = ""

    private var clean: String { name.trimmingCharacters(in: .whitespaces) }

    var body: some View {
        NavigationStack {
            List {
                Section {
                    TextField("Something to buy", text: $name).onSubmit(add).submitLabel(.done)
                    Button("Add to list", action: add).disabled(clean.isEmpty)
                }
                Section {
                    if larder.shopping.isEmpty {
                        Text("The list is empty. Add things here or from a recipe.").foregroundStyle(Color.quiet)
                    }
                    ForEach(larder.shopping) { item in
                        Button { larder.tick(item.id) } label: {
                            HStack(spacing: 12) {
                                Image(systemName: item.ticked ? "checkmark.square.fill" : "square")
                                    .foregroundStyle(item.ticked ? Color.beet : Color.quiet)
                                    .accessibilityHidden(true)
                                Text(item.name)
                                    .strikethrough(item.ticked)
                                    .foregroundStyle(item.ticked ? Color.quiet : Color.primary)
                            }
                            .frame(maxWidth: .infinity, minHeight: 44, alignment: .leading)
                            .contentShape(Rectangle())
                        }
                        .buttonStyle(.plain)
                        .accessibilityValue(item.ticked ? "Ticked" : "Not ticked")
                    }
                }
                Section {
                    Button("Clear ticked things") { larder.clearTicked() }
                        .disabled(!larder.shopping.contains { $0.ticked })
                }
            }
            .navigationTitle("Shopping")
        }
    }

    private func add() {
        if clean.isEmpty { return }
        _ = larder.buy([clean])
        name = ""
    }
}

// MARK: App

final class Turning: NSObject, UIApplicationDelegate {
    func application(_ application: UIApplication,
                     supportedInterfaceOrientationsFor window: UIWindow?) -> UIInterfaceOrientationMask { .allButUpsideDown }
}

@main
struct LarderApp: App {
    @UIApplicationDelegateAdaptor(Turning.self) private var turning
    @State private var larder = Larder()

    var body: some Scene {
        WindowGroup {
            TabView {
                RecipesView().tabItem { Label("Recipes", systemImage: "book") }
                ShoppingView().tabItem { Label("Shopping", systemImage: "cart") }
            }
            .tint(Color.beet)
            .environment(larder)
        }
    }
}
