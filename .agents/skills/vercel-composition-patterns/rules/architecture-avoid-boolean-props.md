---
title: Avoid Boolean Prop Proliferation
impact: CRITICAL
impactDescription: prevents unmaintainable component variants
tags: composition, props, architecture
---

## Avoid Boolean Prop Proliferation

Don't add boolean props like `isThread`, `isEditing`, `isDMThread` to customize
component behavior. Each boolean doubles possible states and creates
unmaintainable conditional logic. Use composition instead.

**Incorrect (boolean props create exponential complexity):**

```tsx
function Composer({
  onSubmit,
  isThread,
  channelId,
  isDMThread,
  dmId,
  isEditing,
  isForwarding,
}: Props) {
  return (
    <form>
      <Header />
      <Input />
      {isDMThread ? (
        <AlsoSendToDMField id={dmId} />
      ) : isThread ? (
        <AlsoSendToChannelField id={channelId} />
      ) : null}
      {isEditing ? (
        <EditActions />
      ) : isForwarding ? (
        <ForwardActions />
      ) : (
        <DefaultActions />
      )}
      <Footer onSubmit={onSubmit} />
    </form>
  )
}
```

**Correct (composition eliminates conditionals):**

Each variant uses the `Composer.Provider` from the compound component example.
The caller supplies the state, actions, and input ref metadata for that variant.

```tsx
type ComposerVariantProps = Pick<ProviderProps, 'state' | 'actions' | 'meta'>

// Channel composer
function ChannelComposer({ state, actions, meta }: ComposerVariantProps) {
  return (
    <Composer.Provider state={state} actions={actions} meta={meta}>
      <Composer.Frame>
        <Composer.Header />
        <Composer.Input />
        <Composer.Footer>
          <Composer.Attachments />
          <Composer.Formatting />
          <Composer.Emojis />
          <Composer.Submit />
        </Composer.Footer>
      </Composer.Frame>
    </Composer.Provider>
  )
}

// Thread composer - adds "also send to channel" field
function ThreadComposer({
  channelId,
  state,
  actions,
  meta,
}: ComposerVariantProps & { channelId: string }) {
  return (
    <Composer.Provider state={state} actions={actions} meta={meta}>
      <Composer.Frame>
        <Composer.Header />
        <Composer.Input />
        <AlsoSendToChannelField id={channelId} />
        <Composer.Footer>
          <Composer.Formatting />
          <Composer.Emojis />
          <Composer.Submit />
        </Composer.Footer>
      </Composer.Frame>
    </Composer.Provider>
  )
}

// Edit composer - different footer actions
function EditComposer({ state, actions, meta }: ComposerVariantProps) {
  return (
    <Composer.Provider state={state} actions={actions} meta={meta}>
      <Composer.Frame>
        <Composer.Input />
        <Composer.Footer>
          <Composer.Formatting />
          <Composer.Emojis />
          <Composer.CancelEdit />
          <Composer.SaveEdit />
        </Composer.Footer>
      </Composer.Frame>
    </Composer.Provider>
  )
}
```

Each variant is explicit about what it renders. We can share internals without
sharing a single monolithic parent.
