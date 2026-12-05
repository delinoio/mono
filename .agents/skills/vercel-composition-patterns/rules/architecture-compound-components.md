---
title: Use Compound Components
impact: HIGH
impactDescription: enables flexible composition without prop drilling
tags: composition, compound-components, architecture
---

## Use Compound Components

Structure complex components as compound components with a shared context. Each
subcomponent accesses shared state via context, not props. Consumers compose the
pieces they need.

**Incorrect (monolithic component with render props):**

```tsx
function Composer({
  renderHeader,
  renderFooter,
  renderActions,
  showAttachments,
  showFormatting,
  showEmojis,
}: Props) {
  return (
    <form>
      {renderHeader?.()}
      <Input />
      {showAttachments && <Attachments />}
      {renderFooter ? (
        renderFooter()
      ) : (
        <Footer>
          {showFormatting && <Formatting />}
          {showEmojis && <Emojis />}
          {renderActions?.()}
        </Footer>
      )}
    </form>
  )
}
```

**Correct (compound components with shared context):**

The `ComposerState`, `ComposerActions`, `ComposerMeta` and
`ComposerContextValue` types come from the context interface rule
(`state-context-interface`).

> **React 19 syntax.** This example reads the context with `use()` and renders
> `<ComposerContext value={...}>` directly. Both need React 19. For React 18,
> use the equivalents in the block after this example.

```tsx
interface ProviderProps {
  children: React.ReactNode
  state: ComposerState
  actions: ComposerActions
  meta: ComposerMeta
}

const ComposerContext = createContext<ComposerContextValue | null>(null)

function useComposerContext() {
  const context = use(ComposerContext)
  if (context === null) {
    throw new Error('Composer components must be rendered inside <Composer.Provider>')
  }
  return context
}

function ComposerProvider({ children, state, actions, meta }: ProviderProps) {
  return (
    <ComposerContext value={{ state, actions, meta }}>
      {children}
    </ComposerContext>
  )
}

function ComposerFrame({ children }: { children: React.ReactNode }) {
  return <form>{children}</form>
}

function ComposerInput({ placeholder }: { placeholder?: string }) {
  const {
    state,
    actions: { update },
    meta: { inputRef },
  } = useComposerContext()
  return (
    <TextInput
      ref={inputRef}
      placeholder={placeholder}
      value={state.input}
      onChangeText={(text) => update((s) => ({ ...s, input: text }))}
    />
  )
}

function ComposerSubmit() {
  const {
    actions: { submit },
  } = useComposerContext()
  return <Button onPress={submit}>Send</Button>
}

function ComposerCancelEdit() {
  const {
    actions: { cancel },
  } = useComposerContext()
  return <Button onPress={cancel}>Cancel</Button>
}

function ComposerSaveEdit() {
  const {
    actions: { submit },
  } = useComposerContext()
  return <Button onPress={submit}>Save</Button>
}

function ComposerMentions() {
  const {
    actions: { update },
  } = useComposerContext()
  return (
    <Button onPress={() => update((s) => ({ ...s, input: s.input + '@' }))}>
      Mention
    </Button>
  )
}

// Export as compound component
const Composer = {
  Provider: ComposerProvider,
  Context: ComposerContext,
  Frame: ComposerFrame,
  Input: ComposerInput,
  Submit: ComposerSubmit,
  Header: ComposerHeader,
  Footer: ComposerFooter,
  Attachments: ComposerAttachments,
  Formatting: ComposerFormatting,
  Emojis: ComposerEmojis,
  CancelEdit: ComposerCancelEdit,
  SaveEdit: ComposerSaveEdit,
  Mentions: ComposerMentions,
}
```

**React 18 equivalent (context read and provider):**

```tsx
function useComposerContext() {
  const context = useContext(ComposerContext)
  if (context === null) {
    throw new Error('Composer components must be rendered inside <Composer.Provider>')
  }
  return context
}

function ComposerProvider({ children, state, actions, meta }: ProviderProps) {
  return (
    <ComposerContext.Provider value={{ state, actions, meta }}>
      {children}
    </ComposerContext.Provider>
  )
}
```

**Usage:**

```tsx
<Composer.Provider state={state} actions={actions} meta={meta}>
  <Composer.Frame>
    <Composer.Header />
    <Composer.Input />
    <Composer.Footer>
      <Composer.Formatting />
      <Composer.Submit />
    </Composer.Footer>
  </Composer.Frame>
</Composer.Provider>
```

Consumers explicitly compose exactly what they need. No hidden conditionals. And the state, actions and meta are dependency-injected by a parent provider, allowing multiple usages of the same component structure.
