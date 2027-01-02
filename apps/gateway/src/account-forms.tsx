// SPDX-License-Identifier: Apache-2.0
import {
  type ReactNode,
  useEffect,
  useId,
  useLayoutEffect,
  useRef,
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
import { asArray, decimalSeparator } from "./format";
import { t } from "./i18n";
import { execute, friendly, type Session, type Values } from "./operations";

interface FormProps {
  initial?: Record<string, string>;
  pending: boolean;
  blocked?: boolean;
  statusFeedback: ReactNode;
  onCancel: () => void;
  onSubmitParams: (params: Values) => void;
}

const maxPoolMembers = 64;
const maxPoolTier = 100;
const maxNameBytes = 512;

/** The gateway counts the UTF-8 bytes of a trimmed account or pool name. */
function fitsNameBytes(text: string): boolean {
  return new TextEncoder().encode(text).length <= maxNameBytes;
}

// The gateway accepts a billing cycle start only in these years.
const minRenewalDate = "2000-01-01";
const maxRenewalDate = "2200-12-31";

/**
 * Reads a tier as an exact whole number from 0 to 100 without rounding.
 * `Number` turns a tiny fraction such as `1e-400` into zero, which would move
 * the member ahead of lower tiers.
 */
function tierNumber(text: string): number | undefined {
  const match = /^\+?(\d+)(?:\.(\d*))?(?:[eE]([+-]?\d+))?$/.exec(text.trim());
  if (!match) return undefined;
  const [, integerPart, fraction = "", exponent = "0"] = match;
  let value = BigInt(`${integerPart}${fraction}`);
  const exponentValue = Number(exponent);
  if (!Number.isSafeInteger(exponentValue)) return undefined;
  const scale = exponentValue - fraction.length;
  if (scale < 0) {
    const zeros = -scale;
    if (zeros > integerPart.length + fraction.length) {
      if (value !== 0n) return undefined;
    } else {
      const divisor = 10n ** BigInt(zeros);
      if (value % divisor !== 0n) return undefined;
      value /= divisor;
    }
  } else if (scale > 0) {
    if (value === 0n) return 0;
    // A nonzero value scaled by three or more places is above 100.
    if (scale > 2) return undefined;
    value *= 10n ** BigInt(scale);
  }
  if (value > BigInt(maxPoolTier)) return undefined;
  return Number(value);
}

/**
 * The decimal pattern of the fee field for the selected language. A period
 * stays valid because the placeholder shows a decimal USD amount.
 */
function feePattern(separator: string): string {
  const decimal =
    separator === "."
      ? "\\."
      : `(?:${separator.replace(/[\\^$.*+?()[\]{}|]/g, "\\$&")}|\\.)`;
  return `[0-9]{1,9}(?:${decimal}[0-9]{1,6})?`;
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
export function OwnAccountCheck({ disabled }: { disabled?: boolean }) {
  return (
    <label className="field-check">
      <span>{t("accounts.thisIsMyOwnAccount")}</span>
      <input name="OwnAccount" type="checkbox" required disabled={disabled} />
    </label>
  );
}

/**
 * Connects an account, or replaces the key of the account in
 * `initial.Reconnect`. The key exists only in its input until the submission.
 */
export function ConnectAccountForm({
  session,
  accounts,
  initial,
  pending,
  blocked,
  statusFeedback,
  onCancel,
  onSubmitParams,
}: FormProps & { session: Session; accounts?: readonly Values[] }) {
  const reconnect = initial?.Reconnect;
  const poolList = useId();
  const nameHint = useId();
  const poolHint = useId();
  const [services, setServices] = useState<Preset[]>();
  const [loadError, setLoadError] = useState("");
  const [attempt, setAttempt] = useState(0);
  const [service, setService] = useState(initial?.Service ?? "");
  const [localError, setLocalError] = useState("");
  const serviceSelect = useRef<HTMLSelectElement>(null);
  const focusServiceAfterRetry = useRef(false);

  useEffect(() => {
    const controller = new AbortController();
    setLoadError("");
    setServices(undefined);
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

  useLayoutEffect(() => {
    if (!focusServiceAfterRetry.current || services === undefined) return;
    focusServiceAfterRetry.current = false;
    serviceSelect.current?.focus();
  }, [services]);

  const preset = services?.find((item) => item.ID === service);
  const tiers = preset?.Plans ?? [];
  const feeSeparator = decimalSeparator();
  const noServices =
    !reconnect && services !== undefined && services.length === 0;

  function handleSubmit(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault();
    if (pending || blocked || noServices) return;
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
      [service, "accounts.fieldService"],
      [Name, "accounts.fieldName"],
      [Pool, "accounts.fieldPool"],
      [Secret, "accounts.fieldKey"],
    ] as const)
      if (!field)
        return setLocalError(t("accounts.checkField", { field: t(label) }));
    for (const [field, label] of [
      [Name, "accounts.fieldName"],
      [Pool, "accounts.fieldPool"],
    ] as const)
      if (!fitsNameBytes(field))
        return setLocalError(t("accounts.nameTooLong", { field: t(label) }));
    if (!reconnect) {
      const listed = accounts
        ? accounts.map((account) => String(account.Key ?? ""))
        : names(initial?.Names);
      if (listed.includes(Name)) {
        const existing = accounts?.find(
          (account) => String(account.Key ?? "") === Name,
        );
        return setLocalError(
          t(
            existing?.Details
              ? "accounts.anAccountWithThisNameReconnect"
              : "accounts.anAccountWithThisName",
          ),
        );
      }
    }
    const renewal = value("Renewal");
    if (renewal && (renewal < minRenewalDate || renewal > maxRenewalDate))
      return setLocalError(
        t("accounts.checkField", { field: t("accounts.nextRenewalOptional") }),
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
    const fee = value("FeeUSD");
    if (fee)
      plan.FeeUSD = feeSeparator === "." ? fee : fee.replace(feeSeparator, ".");
    // The gateway counts the cycles in UTC, so keep the selected calendar day.
    if (renewal) plan.CycleStart = `${renewal}T00:00:00Z`;
    if (Object.keys(plan).length) params.Plan = plan;
    form.querySelector<HTMLInputElement>("[name=Secret]")!.value = "";
    onSubmitParams(params);
  }

  return (
    <form autoComplete="off" onSubmit={handleSubmit}>
      {reconnect ? (
        <p className="dialog-help">
          {t("accounts.enterANewKeyFor", {
            serviceName: initial?.ServiceName,
            account: reconnect,
          })}
        </p>
      ) : (
        <>
          <label>
            <span>{t("accounts.fieldService")}</span>
            <select
              ref={serviceSelect}
              name="Service"
              required
              disabled={pending || noServices}
              value={service}
              onChange={(event) => {
                if (pending) return;
                setService(event.target.value);
              }}
            >
              <option value="">
                {services?.length === 0
                  ? t("accounts.noSupportedServices")
                  : services
                    ? t("accounts.chooseYourSubscription")
                    : loadError
                      ? t("accounts.servicesUnavailable")
                      : t("accounts.loadingServices")}
              </option>
              {services?.map((item) => (
                <option key={item.ID} value={item.ID}>
                  {item.Name}
                </option>
              ))}
            </select>
          </label>
          {noServices && (
            <div className="notice" role="alert">
              <p>{t("accounts.noSupportedServicesHelp")}</p>
              <button
                type="button"
                className="small mt-sm"
                disabled={pending}
                onClick={() => {
                  focusServiceAfterRetry.current = !reconnect;
                  setAttempt((n) => n + 1);
                }}
              >
                {t("accounts.retry")}
              </button>
            </div>
          )}
          <div className="form-grid-2">
            <div className="field-group">
              <label>
                <span>{t("accounts.fieldName")}</span>
                <input
                  name="Name"
                  required
                  spellCheck={false}
                  placeholder="go-1"
                  readOnly={pending}
                  aria-describedby={nameHint}
                />
              </label>
              <p id={nameHint} className="caption">
                {t("accounts.nameLimit")}
              </p>
            </div>
            <div className="field-group">
              <label>
                <span>{t("accounts.fieldPool")}</span>
                <input
                  name="Pool"
                  required
                  spellCheck={false}
                  placeholder="coding-pool"
                  list={poolList}
                  defaultValue={initial?.Pool}
                  readOnly={pending}
                  aria-describedby={poolHint}
                />
              </label>
              <p id={poolHint} className="caption">
                {t("accounts.nameLimit")}
              </p>
            </div>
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
            disabled={pending}
            onClick={() => {
              focusServiceAfterRetry.current = !reconnect;
              setAttempt((n) => n + 1);
            }}
          >
            {t("accounts.retry")}
          </button>
        </div>
      )}
      {reconnect && !initial?.Pool && (
        <div className="field-group">
          <label>
            <span>{t("accounts.fieldPool")}</span>
            <input
              name="Pool"
              required
              spellCheck={false}
              placeholder="coding-pool"
              readOnly={pending}
              aria-describedby={poolHint}
            />
          </label>
          <p id={poolHint} className="caption">
            {t("accounts.nameLimit")}
          </p>
        </div>
      )}
      <div className="field-group">
        <label>
          <span>{t("common.key")}</span>
          <input
            name="Secret"
            type="password"
            required
            autoComplete="off"
            readOnly={pending}
          />
        </label>
        {preset && (
          <ExternalLink href={preset.KeyURL}>
            {t("accounts.createAKeyAt", { name: preset.Name })}
          </ExternalLink>
        )}
      </div>
      {!reconnect && (
        <details className="raw-details">
          <summary>{t("accounts.optionalPlanFeeAndRenewal")}</summary>
          <div className="section-stack" key={service}>
            {tiers.length > 0 && (
              <label>
                <span>{t("accounts.planOptional")}</span>
                <select name="Plan" disabled={pending}>
                  <option value="">{t("accounts.notSpecified")}</option>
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
                <span>{t("accounts.feePerCycleInUsd")}</span>
                <input
                  name="FeeUSD"
                  inputMode="decimal"
                  pattern={feePattern(feeSeparator)}
                  title={t("accounts.aDecimalAmountSuchAs")}
                  placeholder="13.99"
                  readOnly={pending}
                />
              </label>
              <label>
                <span>{t("accounts.nextRenewalOptional")}</span>
                <input
                  name="Renewal"
                  type="date"
                  min={minRenewalDate}
                  max={maxRenewalDate}
                  readOnly={pending}
                />
              </label>
            </div>
          </div>
        </details>
      )}
      <div className="field-group">
        <OwnAccountCheck key={service} disabled={pending} />
        {preset && (
          <ExternalLink href={preset.References?.Policy}>
            {t("accounts.readTheTermsOf", { name: preset.Name })}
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
          {t("common.cancel")}
        </button>
        <button className="primary" disabled={pending || blocked || noServices}>
          {reconnect ? t("common.reconnect") : t("accounts.connectAccount")}
        </button>
      </div>
    </form>
  );
}

/** Replaces the pool in `initial.Pool` with the accounts in `initial.Names`. */
export function PoolForm({
  initial,
  pending,
  blocked,
  statusFeedback,
  onCancel,
  onSubmitParams,
  onDelete,
}: FormProps & { onDelete?: (name: string) => void }) {
  const [stored] = useState<Pool>(() => JSON.parse(initial!.Pool));
  const [localError, setLocalError] = useState("");
  const [strategy, setStrategy] = useState(
    stored.Strategy ?? PoolStrategy.ResetSoonest,
  );
  const ordered = strategy === PoolStrategy.Ordered;
  const memberId = useId();
  const memberCheckboxes = useRef(new Map<string, HTMLInputElement>());
  const pendingFocus = useRef<string | null>(null);
  // Start with the stored member order, followed by the owner's other accounts.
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
  const selectedIndices = choices.flatMap((choice, index) =>
    choice.selected ? [index] : [],
  );
  const selectedCount = selectedIndices.length;

  useLayoutEffect(() => {
    const key = pendingFocus.current;
    if (key === null) return;
    pendingFocus.current = null;
    memberCheckboxes.current.get(key)?.focus();
  }, [choices]);

  function change(index: number, patch: Partial<(typeof choices)[number]>) {
    if (pending) return;
    setLocalError("");
    setChoices((current) =>
      current.map((item, i) => (i === index ? { ...item, ...patch } : item)),
    );
  }

  function moveMember(index: number, target: number | undefined) {
    if (pending || target === undefined) return;
    pendingFocus.current = choices[index].Key;
    setChoices((current) => {
      const next = [...current];
      [next[index], next[target]] = [next[target], next[index]];
      return next;
    });
  }

  function handleSubmit(event: SubmitEvent<HTMLFormElement>) {
    event.preventDefault();
    if (pending || blocked || selectedCount > maxPoolMembers) return;
    setLocalError("");
    const Members: PoolMember[] = [];
    for (const choice of choices) {
      if (!choice.selected) continue;
      const Tier = tierNumber(choice.Tier);
      if (Tier === undefined) {
        setLocalError(
          t("form.enterAWholeNumberInRange", {
            label: t("accounts.tierOf", { key: choice.Key }),
            max: String(maxPoolTier),
          }),
        );
        return;
      }
      Members.push({ Key: choice.Key, Tier });
    }
    const params: Values = { Name: stored.Name, Strategy: strategy, Members };
    // This form does not show the model names of a pool. Keep them.
    if (stored.Models) params.Models = stored.Models;
    onSubmitParams(params);
  }

  return (
    <form autoComplete="off" noValidate onSubmit={handleSubmit}>
      <label>
        <span>{t("accounts.orderOfTheAccounts")}</span>
        <select
          disabled={pending}
          value={strategy}
          onChange={(event) => {
            if (pending) return;
            setStrategy(event.target.value as PoolStrategy);
          }}
        >
          {Object.values(PoolStrategy).map((value) => (
            <option key={value} value={value}>
              {t(strategyLabels[value])}
            </option>
          ))}
        </select>
      </label>
      <fieldset className="route-builder-card">
        <legend className="caption">{t("common.accounts")}</legend>
        <p className="caption">{t("accounts.anAccountOfAHigher")}</p>
        {selectedCount >= maxPoolMembers && (
          <p className="caption">
            {t("accounts.poolMemberLimit", { count: maxPoolMembers })}
          </p>
        )}
        {choices.length === 0 && (
          <p className="caption">{t("accounts.youHaveNoAccountsTo")}</p>
        )}
        {choices.map(({ Key, Tier, selected }, index) => {
          const position = selectedIndices.indexOf(index);
          const previous = selectedIndices[position - 1];
          const next = selectedIndices[position + 1];
          const nameId = `${memberId}-${index}`;
          const upId = `${nameId}-up`;
          const downId = `${nameId}-down`;
          return (
            <div
              className={
                ordered ? "pool-member pool-member-ordered" : "pool-member"
              }
              key={Key}
            >
              <label className="field-check">
                <span id={nameId}>{Key}</span>
                <input
                  ref={(element) => {
                    if (element) memberCheckboxes.current.set(Key, element);
                    else memberCheckboxes.current.delete(Key);
                  }}
                  type="checkbox"
                  checked={selected}
                  disabled={
                    pending || (!selected && selectedCount >= maxPoolMembers)
                  }
                  onChange={(event) =>
                    change(index, { selected: event.target.checked })
                  }
                />
              </label>
              <label>
                <span>{t("accounts.tier")}</span>
                <input
                  type="number"
                  min={0}
                  max={100}
                  step={1}
                  required
                  aria-label={t("accounts.tierOf", { key: Key })}
                  disabled={pending || !selected}
                  value={Tier}
                  onChange={(event) =>
                    change(index, { Tier: event.target.value })
                  }
                />
              </label>
              {ordered && selected && (
                <div className="row">
                  <button
                    id={upId}
                    aria-labelledby={`${upId} ${nameId}`}
                    type="button"
                    className="ghost small"
                    disabled={pending || previous === undefined}
                    onClick={() => moveMember(index, previous)}
                  >
                    {t("common.moveUp")}
                  </button>
                  <button
                    id={downId}
                    aria-labelledby={`${downId} ${nameId}`}
                    type="button"
                    className="ghost small"
                    disabled={pending || next === undefined}
                    onClick={() => moveMember(index, next)}
                  >
                    {t("common.moveDown")}
                  </button>
                </div>
              )}
            </div>
          );
        })}
      </fieldset>
      {localError && (
        <p className="notice" role="alert">
          {localError}
        </p>
      )}
      {statusFeedback}
      <div className="dialog-footer">
        {onDelete && (
          <button
            type="button"
            className="danger-subtle"
            disabled={pending}
            onClick={() => onDelete(stored.Name)}
          >
            {t("accounts.deletePool")}
          </button>
        )}
        <button
          type="button"
          className="secondary"
          disabled={pending}
          onClick={onCancel}
        >
          {t("common.cancel")}
        </button>
        <button
          className="primary"
          disabled={pending || blocked || selectedCount > maxPoolMembers}
        >
          {t("accounts.savePool")}
        </button>
      </div>
    </form>
  );
}
