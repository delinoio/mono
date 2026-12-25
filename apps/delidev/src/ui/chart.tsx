// SPDX-License-Identifier: Apache-2.0
import {
  type KeyboardEvent,
  type PointerEvent,
  useLayoutEffect,
  useRef,
  useState,
} from "react";
import { formatNumber } from "../format.ts";
import { useI18n } from "../i18n.ts";
import { DataTable } from "./table.tsx";

export interface ChartSeries {
  label: string;
  /** A missing value is `null`, which is not zero. */
  points: { label: string; value: number | null }[];
}

/** The number of `--series-*` colors. More series are in the table only. */
const MAX_LINES = 5;
const HEIGHT = 180;
const PADDING = { top: 8, right: 8, bottom: 24, left: 8 };

/** Splits a line at its missing values, so that it shows a gap there. */
export function segmentsOf(points: ChartSeries["points"]) {
  const segments: { at: number; value: number }[][] = [[]];
  points.forEach(({ value }, at) => {
    if (value === null) segments.push([]);
    else segments.at(-1)?.push({ at, value });
  });
  return segments.filter((segment) => segment.length > 0);
}

/** Lines over a common axis, with the values of the selected position. */
export function LineChart({
  title,
  series,
  formatLabel = (label) => label,
}: {
  title: string;
  series: ChartSeries[];
  formatLabel?: (label: string) => string;
}) {
  const { lang, t } = useI18n();
  const frame = useRef<HTMLDivElement>(null);
  const [width, setWidth] = useState(320);
  const [selected, setSelected] = useState<number | null>(null);

  useLayoutEffect(() => {
    const element = frame.current;
    if (!element || typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(() => setWidth(element.clientWidth));
    observer.observe(element);
    return () => observer.disconnect();
  }, []);

  const lines = series.slice(0, MAX_LINES);
  const labels = series.reduce<ChartSeries["points"]>(
    (longest, { points }) =>
      points.length > longest.length ? points : longest,
    [],
  );
  const count = labels.length;
  if (count === 0) return null;

  const values = lines.flatMap(({ points }) =>
    points.flatMap(({ value }) => value ?? []),
  );
  const max = Math.max(0, ...values);
  const min = Math.min(0, ...values);
  const range = max - min || 1;
  const innerWidth = width - PADDING.left - PADDING.right;
  const innerHeight = HEIGHT - PADDING.top - PADDING.bottom;
  const x = (index: number) =>
    PADDING.left +
    (count === 1 ? innerWidth / 2 : (index / (count - 1)) * innerWidth);
  const y = (value: number) =>
    PADDING.top + ((max - value) / range) * innerHeight;

  // Without a selection, the newest values are the useful ones.
  const position = Math.min(selected ?? count - 1, count - 1);
  const number = (value: number | null | undefined) =>
    value === undefined || value === null ? "–" : formatNumber(value, lang, 2);

  const select = (event: PointerEvent<SVGSVGElement>) => {
    const box = event.currentTarget.getBoundingClientRect();
    const ratio = (event.clientX - box.left - PADDING.left) / innerWidth;
    setSelected(
      Math.max(0, Math.min(count - 1, Math.round(ratio * (count - 1)))),
    );
  };
  const move = (event: KeyboardEvent) => {
    const step = { ArrowLeft: -1, ArrowRight: 1 }[event.key];
    if (step === undefined) return;
    event.preventDefault();
    setSelected(Math.max(0, Math.min(count - 1, position + step)));
  };

  return (
    <figure className="chart">
      <figcaption aria-live="polite">
        <span className="muted">
          {formatLabel(labels[position]?.label ?? "")}
        </span>
        <ul className="chart-legend">
          {lines.map((line, index) => (
            <li key={index}>
              <span
                className="chart-key"
                data-series={index + 1}
                aria-hidden="true"
              />
              <strong>{number(line.points[position]?.value)}</strong>{" "}
              {line.label}
            </li>
          ))}
        </ul>
      </figcaption>
      <div
        ref={frame}
        className="chart-frame"
        role="img"
        aria-label={t("chart.label", { title })}
        tabIndex={0}
        onKeyDown={move}
      >
        <svg
          width={width}
          height={HEIGHT}
          aria-hidden="true"
          onPointerMove={select}
          onPointerDown={select}
          onPointerLeave={(event) => {
            // A finger leaves the chart after each tap.
            if (event.pointerType === "mouse") setSelected(null);
          }}
        >
          {[max, min + range / 2].map((value) => (
            <g key={value}>
              <line
                className="chart-grid"
                x1={PADDING.left}
                x2={width - PADDING.right}
                y1={y(value)}
                y2={y(value)}
              />
              <text className="chart-tick" x={PADDING.left} y={y(value) + 13}>
                {number(value)}
              </text>
            </g>
          ))}
          <line
            className="chart-axis"
            x1={PADDING.left}
            x2={width - PADDING.right}
            y1={y(0)}
            y2={y(0)}
          />
          <line
            className="chart-cursor"
            x1={x(position)}
            x2={x(position)}
            y1={PADDING.top}
            y2={HEIGHT - PADDING.bottom}
          />
          {lines.map(({ points }, index) => {
            const value = points[position]?.value ?? null;
            return (
              <g key={index} data-series={index + 1}>
                {segmentsOf(points).map((segment) =>
                  segment.length === 1 ? (
                    <circle
                      key={segment[0]?.at}
                      className="chart-dot"
                      cx={x(segment[0]?.at ?? 0)}
                      cy={y(segment[0]?.value ?? 0)}
                      r={2.5}
                    />
                  ) : (
                    <polyline
                      key={segment[0]?.at}
                      className="chart-line"
                      points={segment
                        .map(({ at, value }) => `${x(at)},${y(value)}`)
                        .join(" ")}
                    />
                  ),
                )}
                {value === null ? null : (
                  <circle
                    className="chart-dot"
                    cx={x(position)}
                    cy={y(value)}
                    r={4}
                  />
                )}
              </g>
            );
          })}
          <text className="chart-tick" x={PADDING.left} y={HEIGHT - 6}>
            {formatLabel(labels[0]?.label ?? "")}
          </text>
          {count > 1 ? (
            <text
              className="chart-tick"
              x={width - PADDING.right}
              y={HEIGHT - 6}
              textAnchor="end"
            >
              {formatLabel(labels[count - 1]?.label ?? "")}
            </text>
          ) : null}
        </svg>
      </div>
      {series.length > MAX_LINES ? (
        <p className="muted">{t("chart.moreSeries", { count: MAX_LINES })}</p>
      ) : null}
      <details className="chart-table">
        <summary>{t("chart.showTable")}</summary>
        <DataTable
          label={title}
          columns={["", ...series.map(({ label }) => label)]}
          rows={labels.map(({ label }, index) => [
            formatLabel(label),
            ...series.map(({ points }) => number(points[index]?.value)),
          ])}
        />
      </details>
    </figure>
  );
}
