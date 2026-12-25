// SPDX-License-Identifier: Apache-2.0
import {
  type ReactNode,
  useEffect,
  useId,
  useState,
  type SubmitEvent,
} from "react";
import {
  formatMoney,
  type Pool,
  type PoolMember,
  PoolStrategy,
  type Preset,
  strategyLabels,
  subscriptions,
} from "./accounts";
import { asArray } from "./format";
import { execute, friendly, type Session, type Values } from "./operations";

interface FormProps {
  initial?: Record<string, string>;
  pending: boolean;
  statusFeedback: ReactNode;
  onCancel: () => void;
  onSubmitParams: (params: Values) => void;
}

function names(json: string | undefined): string[] {
  return json ? JSON.parse(json) : [];
}

function ExternalLink({
  href,
  children,
}: {
  href: string | undefined;
  children: ReactNode;
}) {
  // The catalog comes from the gateway. Never follow another scheme from it.
  if (!href?.startsWith("https://")) return null;
  return (
    <a className="help-link" href={href} target="_blank" rel="noreferrer">
      {children}
      <span aria-hidden="true"> ↗</span>
    </a>
  );
}

/** The statement that the gateway records with each new key of an own account. */
export function OwnAccountCheck() {
  return (
    <label className="field-check">
      <span>
        This is my own account, and the provider's terms allow this use
      </span>
      <input name="OwnAccount" type="checkbox" required />
    </label>
  );
}

/**
 * Connects an account, or replaces the key of the account in
 * `initial.Reconnect`. The key exists only in its input until the submission.
 */
export function ConnectAccountForm({
  session,
  initial,
  pending,
  statusFeedback,
  onCancel,
  onSubmitParams,
}: FormProps & { session: Session }) {
  const reconnect = initial?.Reconnect;
  const poolList = useId();
  const [services, setServices] = useState<Preset[]>();
  const [loadError, setLoadError] = useState("");
  const [attempt, setAttempt] = useState(0);
  const [service, setService] = useState(initial?.Service ?? "");
  const [localError, setLocalError] = useState("");

  useEffect(() => {
    const controller = new AbortController();
    setLoadError("");
    execute(session, "catalog.search", {}, controller.signal).then(
      ({ data }) => {
        if (!controller.signal.aborted)
          setServices(subscriptions(asArray<Preset>(data)));
      },
      (error) => {
        if (!controller.signal.aborted) setLoadError(friendly(error));
      },
    );
    return () => controller.abort();
  }, [attempt]);

  const preset = services?.find((item) => item.ID === service);
  const tiers = preset?.Plans ?? [];

  function handleSubmit(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault();
    setLocalError("");
    const form = event.currentTarget;
    const value = (name: string) => {
      const raw = new FormData(form).get(name);
      return typeof raw === "string" ? raw.trim() : "";
    };
    const Name = reconnect || value("Name");
    const Pool = initial?.Pool && reconnect ? initial.Pool : value("Pool");
    const Secret = value("Secret");
    for (const [field, label] of [
      [service, "Service"],
      [Name, "Account name"],
      [Pool, "Pool"],
      [Secret, "Key"],
    ])
      if (!field) return setLocalError(`Check ${label}.`);
    if (!reconnect && names(initial?.Names).includes(Name))
      return setLocalError(
        "An account with this name exists. Choose a new name.",
      );
    const params: Values = {
      Service: service,
      Name,
      Pool,
      Secret,
      OwnAccount: true,
    };
    const plan: Values = {};
    if (value("Plan")) plan.Name = value("Plan");
    if (value("FeeUSD")) plan.FeeUSD = value("FeeUSD");
    // The gateway counts the cycles in UTC, so keep the selected calendar day.
    if (value("Renewal")) plan.CycleStart = `${value("Renewal")}T00:00:00Z`;
    if (Object.keys(plan).length) params.Plan = plan;
    form.querySelector<HTMLInputElement>("[name=Secret]")!.value = "";
    onSubmitParams(params);
  }

  return (
    <form autoComplete="off" onSubmit={handleSubmit}>
      {reconnect ? (
        <p className="dialog-help">
          Enter a new {initial?.ServiceName} key for {reconnect}. The pool and
          the plan stay the same.
        </p>
      ) : (
        <>
          <label>
            <span>Service</span>
            <select
              name="Service"
              required
              value={service}
              onChange={(event) => setService(event.target.value)}
            >
              <option value="">
                {services
                  ? "Choose your subscription"
                  : loadError
                    ? "Services unavailable"
                    : "Loading services…"}
              </option>
              {services?.map((item) => (
                <option key={item.ID} value={item.ID}>
                  {item.Name}
                </option>
              ))}
            </select>
          </label>
          <div className="form-grid-2">
            <label>
              <span>Account name</span>
              <input
                name="Name"
                required
                spellCheck={false}
                placeholder="go-1"
              />
            </label>
            <label>
              <span>Pool</span>
              <input
                name="Pool"
                required
                spellCheck={false}
                placeholder="coding-pool"
                list={poolList}
                defaultValue={initial?.Pool}
              />
            </label>
          </div>
          <datalist id={poolList}>
            {names(initial?.Pools).map((pool) => (
              <option key={pool} value={pool} />
            ))}
          </datalist>
        </>
      )}
      {loadError && (
        <div className="notice" role="alert">
          <p>{loadError}</p>
          <button
            type="button"
            className="small mt-sm"
            onClick={() => setAttempt((n) => n + 1)}
          >
            Retry
          </button>
        </div>
      )}
      {reconnect && !initial?.Pool && (
        <label>
          <span>Pool</span>
          <input
            name="Pool"
            required
            spellCheck={false}
            placeholder="coding-pool"
          />
        </label>
      )}
      <div className="field-group">
        <label>
          <span>Key</span>
          <input name="Secret" type="password" required autoComplete="off" />
        </label>
        {preset && (
          <ExternalLink href={preset.KeyURL}>
            Create a key at {preset.Name}
          </ExternalLink>
        )}
      </div>
      {!reconnect && (
        <details className="raw-details">
          <summary>Optional plan, fee &amp; renewal date</summary>
          <div className="section-stack">
            {tiers.length > 0 && (
              <label key={service}>
                <span>Plan (optional)</span>
                <select name="Plan">
                  <option value="">Not specified</option>
                  {tiers.map(({ Name, FeeUSD }) => (
                    <option key={Name} value={Name}>
                      {Name}
                      {FeeUSD && ` · ${formatMoney(Number(FeeUSD))}`}
                    </option>
                  ))}
                </select>
              </label>
            )}
            <div className="form-grid-2">
              <label>
                <span>Fee per cycle in USD (optional)</span>
                <input
                  name="FeeUSD"
                  inputMode="decimal"
                  pattern="[0-9]{1,9}(\.[0-9]{1,6})?"
                  title="A decimal amount, such as 10 or 13.99"
                  placeholder="13.99"
                />
              </label>
              <label>
                <span>Next renewal (optional)</span>
                <input name="Renewal" type="date" />
              </label>
            </div>
          </div>
        </details>
      )}
      <div className="field-group">
        <OwnAccountCheck />
        {preset && (
          <ExternalLink href={preset.References?.Policy}>
            Read the terms of {preset.Name}
          </ExternalLink>
        )}
      </div>
      {localError && (
        <p className="notice" role="alert">
          {localError}
        </p>
      )}
      {statusFeedback}
      <div className="dialog-footer">
        <button
          type="button"
          className="secondary"
          disabled={pending}
          onClick={onCancel}
        >
          Cancel
        </button>
        <button className="primary" disabled={pending}>
          {reconnect ? "Reconnect" : "Connect account"}
        </button>
      </div>
    </form>
  );
}

/** Replaces the pool in `initial.Pool` with the accounts in `initial.Names`. */
export function PoolForm({
  initial,
  pending,
  statusFeedback,
  onCancel,
  onSubmitParams,
  onDelete,
}: FormProps & { onDelete?: (name: string) => void }) {
  const [stored] = useState<Pool>(() => JSON.parse(initial!.Pool));
  const [strategy, setStrategy] = useState(
    stored.Strategy ?? PoolStrategy.ResetSoonest,
  );
  // Members keep their order. The other accounts of the person follow.
  const [choices, setChoices] = useState(() => {
    const members = stored.Members ?? [];
    return [
      ...members.map(({ Key, Tier = 0 }) => ({
        Key,
        Tier: String(Tier),
        selected: true,
      })),
      ...names(initial?.Names)
        .filter((name) => !members.some((member) => member.Key === name))
        .map((Key) => ({ Key, Tier: "0", selected: false })),
    ];
  });

  function change(index: number, patch: Partial<(typeof choices)[number]>) {
    setChoices((current) =>
      current.map((item, i) => (i === index ? { ...item, ...patch } : item)),
    );
  }

  function handleSubmit(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault();
    const Members: PoolMember[] = choices
      .filter((choice) => choice.selected)
      .map(({ Key, Tier }) => ({ Key, Tier: Number(Tier) }));
    const params: Values = { Name: stored.Name, Strategy: strategy, Members };
    // This form does not show the model names of a pool. Keep them.
    if (stored.Models) params.Models = stored.Models;
    onSubmitParams(params);
  }

  return (
    <form autoComplete="off" onSubmit={handleSubmit}>
      <label>
        <span>Order of the accounts</span>
        <select
          value={strategy}
          onChange={(event) => setStrategy(event.target.value as PoolStrategy)}
        >
          {Object.values(PoolStrategy).map((value) => (
            <option key={value} value={value}>
              {strategyLabels[value]}
            </option>
          ))}
        </select>
      </label>
      <fieldset className="route-builder-card">
        <legend className="caption">Accounts</legend>
        <p className="caption">
          An account of a higher tier serves only when no account of a lower
          tier can.
        </p>
        {choices.length === 0 && (
          <p className="caption">You have no accounts to add.</p>
        )}
        {choices.map(({ Key, Tier, selected }, index) => (
          <div className="pool-member" key={Key}>
            <label className="field-check">
              <span>{Key}</span>
              <input
                type="checkbox"
                checked={selected}
                onChange={(event) =>
                  change(index, { selected: event.target.checked })
                }
              />
            </label>
            <label>
              <span>Tier</span>
              <input
                type="number"
                min={0}
                max={100}
                step={1}
                required
                aria-label={`Tier of ${Key}`}
                disabled={!selected}
                value={Tier}
                onChange={(event) =>
                  change(index, { Tier: event.target.value })
                }
              />
            </label>
          </div>
        ))}
      </fieldset>
      {statusFeedback}
      <div className="dialog-footer">
        {onDelete && (
          <button
            type="button"
            className="danger-subtle"
            disabled={pending}
            onClick={() => onDelete(stored.Name)}
          >
            Delete pool
          </button>
        )}
        <button
          type="button"
          className="secondary"
          disabled={pending}
          onClick={onCancel}
        >
          Cancel
        </button>
        <button className="primary" disabled={pending}>
          Save pool
        </button>
      </div>
    </form>
  );
}
