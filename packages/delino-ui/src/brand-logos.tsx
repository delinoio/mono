// SPDX-License-Identifier: Apache-2.0
import { useId } from "react";

/** Canonical brand and service identifiers in the Delino logo system. */
export enum DelinoProduct {
  Delino = "delino",
  Accounts = "accounts",
  Console = "console",
  DeliDev = "delidev",
  Gateway = "gateway",
  Lino = "lino",
  OwnSand = "ownsand",
  SandCrew = "sandcrew",
  SandFlow = "sandflow",
  SandRun = "sandrun",
}

const PRODUCT_ALIASES: Record<string, DelinoProduct> = {
  delino: DelinoProduct.Delino,
  accounts: DelinoProduct.Accounts,
  "delino accounts": DelinoProduct.Accounts,
  console: DelinoProduct.Console,
  "delino console": DelinoProduct.Console,
  delidev: DelinoProduct.DeliDev,
  gateway: DelinoProduct.Gateway,
  "delino gateway": DelinoProduct.Gateway,
  "gateway cloud": DelinoProduct.Gateway,
  "gateway-cloud": DelinoProduct.Gateway,
  "delino gateway cloud": DelinoProduct.Gateway,
  lino: DelinoProduct.Lino,
  ownsand: DelinoProduct.OwnSand,
  sandcrew: DelinoProduct.SandCrew,
  sandflow: DelinoProduct.SandFlow,
  sandrun: DelinoProduct.SandRun,
};

/** Resolves a product enum, app switcher id, or display name to a canonical product mark. */
export function resolveDelinoProduct(
  product?: DelinoProduct | string,
): DelinoProduct {
  if (!product) return DelinoProduct.Delino;
  const normalized = product.trim().toLowerCase();
  // Own keys only, so that "constructor" and "__proto__" are unknown names.
  return Object.prototype.hasOwnProperty.call(PRODUCT_ALIASES, normalized)
    ? PRODUCT_ALIASES[normalized]
    : DelinoProduct.Delino;
}

export interface DelinoLogoMarkProps {
  /** Product mark to render. Defaults to the parent Delino `dL` mark. */
  product?: DelinoProduct | string;
  /** Rendered width and height in pixels (defaults to 24). */
  size?: number;
  className?: string;
}

/**
 * Pure vector brand mark for Delino and each Delino service.
 * Uses `useId()` so gradient, mask, and clip-path IDs never collide when
 * multiple marks render on the same document.
 */
export function DelinoLogoMark({
  product,
  size = 24,
  className,
}: DelinoLogoMarkProps) {
  const uid = useId().replace(/:/g, "");
  const resolved = resolveDelinoProduct(product);
  const id = (suffix: string) => `dui-logo-${uid}-${suffix}`;

  return (
    <svg
      viewBox="0 0 512 512"
      width={size}
      height={size}
      fill="none"
      aria-hidden="true"
      data-product={resolved}
      className={className ? `dui-brand-mark ${className}` : "dui-brand-mark"}
    >
      {renderMarkContent(resolved, id)}
    </svg>
  );
}

function renderMarkContent(
  product: DelinoProduct,
  id: (suffix: string) => string,
) {
  switch (product) {
    case DelinoProduct.Lino:
      return (
        <>
          <defs>
            <linearGradient
              id={id("l")}
              x1="150"
              y1="68"
              x2="290"
              y2="444"
              gradientUnits="userSpaceOnUse"
            >
              <stop offset="0%" stopColor="#F9CA63" />
              <stop offset="38%" stopColor="#FA8B68" />
              <stop offset="72%" stopColor="#F55078" />
              <stop offset="100%" stopColor="#EF397E" />
            </linearGradient>
            <linearGradient
              id={id("lf")}
              x1="194"
              y1="292"
              x2="262"
              y2="442"
              gradientUnits="userSpaceOnUse"
            >
              <stop offset="0%" stopColor="#B91D5A" />
              <stop offset="100%" stopColor="#DF316E" />
            </linearGradient>
            <linearGradient
              id={id("om")}
              x1="264"
              y1="140"
              x2="400"
              y2="270"
              gradientUnits="userSpaceOnUse"
            >
              <stop offset="0%" stopColor="#00EEB8" />
              <stop offset="48%" stopColor="#0A98EE" />
              <stop offset="100%" stopColor="#1444E6" />
            </linearGradient>
            <linearGradient
              id={id("of1")}
              x1="332"
              y1="125"
              x2="395"
              y2="225"
              gradientUnits="userSpaceOnUse"
            >
              <stop offset="0%" stopColor="#00AE9D" />
              <stop offset="100%" stopColor="#0E5CD6" />
            </linearGradient>
            <linearGradient
              id={id("of2")}
              x1="280"
              y1="200"
              x2="355"
              y2="282"
              gradientUnits="userSpaceOnUse"
            >
              <stop offset="0%" stopColor="#0948C8" />
              <stop offset="100%" stopColor="#1136C8" />
            </linearGradient>
            <clipPath id={id("lc")}>
              <path d="M149.5 68C176.3 68 198 89.7 198 116.5V296C198 323 220 345 247 345H362.5C389.3 345 411 366.7 411 393.5C411 420.3 389.3 442 362.5 442H244C165 442 101 378 101 299V116.5C101 89.7 122.7 68 149.5 68Z" />
            </clipPath>
            <mask id={id("omask")}>
              <rect width="512" height="512" fill="black" />
              <circle cx="332" cy="204" r="79" fill="white" />
              <circle cx="332" cy="204" r="37" fill="black" />
            </mask>
          </defs>
          <path
            d="M149.5 68C176.3 68 198 89.7 198 116.5V296C198 323 220 345 247 345H362.5C389.3 345 411 366.7 411 393.5C411 420.3 389.3 442 362.5 442H244C165 442 101 378 101 299V116.5C101 89.7 122.7 68 149.5 68Z"
            fill={`url(#${id("l")})`}
          />
          <path
            clipPath={`url(#${id("lc")})`}
            d="M198 280C196 338 228 408 286 442H238C194 434 172 372 186 312L198 280Z"
            fill={`url(#${id("lf")})`}
            opacity="0.52"
          />
          <path
            clipPath={`url(#${id("lc")})`}
            d="M198 296C198 323 220 345 247 345H270C234 356 218 394 242 442H220C196 406 188 342 198 296Z"
            fill="#B51C58"
            opacity="0.28"
          />
          <g mask={`url(#${id("omask")})`}>
            <circle cx="332" cy="204" r="79" fill={`url(#${id("om")})`} />
            <path
              d="M332 125C368 125 395 162 372 204C364 176 346 154 316 144C321 131 326 125 332 125Z"
              fill={`url(#${id("of1")})`}
              opacity="0.45"
            />
            <path
              d="M332 283C294 283 268 244 294 202C300 232 320 256 352 264C346 277 339 283 332 283Z"
              fill={`url(#${id("of2")})`}
              opacity="0.48"
            />
          </g>
        </>
      );

    case DelinoProduct.DeliDev:
      return (
        <>
          <defs>
            <linearGradient
              id={id("lt")}
              x1="228"
              y1="100"
              x2="64"
              y2="275"
              gradientUnits="userSpaceOnUse"
            >
              <stop offset="0%" stopColor="#00EEB6" />
              <stop offset="52%" stopColor="#0C9DF0" />
              <stop offset="100%" stopColor="#1456EB" />
            </linearGradient>
            <linearGradient
              id={id("lb")}
              x1="72"
              y1="242"
              x2="225"
              y2="412"
              gradientUnits="userSpaceOnUse"
            >
              <stop offset="0%" stopColor="#1658F2" />
              <stop offset="55%" stopColor="#1236E4" />
              <stop offset="100%" stopColor="#091AD2" />
            </linearGradient>
            <linearGradient
              id={id("rt")}
              x1="286"
              y1="100"
              x2="452"
              y2="270"
              gradientUnits="userSpaceOnUse"
            >
              <stop offset="0%" stopColor="#F9C862" />
              <stop offset="55%" stopColor="#FA8B67" />
              <stop offset="100%" stopColor="#F7686D" />
            </linearGradient>
            <linearGradient
              id={id("rb")}
              x1="444"
              y1="248"
              x2="290"
              y2="412"
              gradientUnits="userSpaceOnUse"
            >
              <stop offset="0%" stopColor="#F65970" />
              <stop offset="55%" stopColor="#F34179" />
              <stop offset="100%" stopColor="#EE357E" />
            </linearGradient>
            <clipPath id={id("lc")}>
              <path d="M183.4 95.3C198.2 80.5 222.2 80.5 237 95.3C251.8 110.1 251.8 134.1 237 148.9L129.9 256L237 363.1C251.8 377.9 251.8 401.9 237 416.7C222.2 431.5 198.2 431.5 183.4 416.7L57.5 290.8C38.3 271.6 38.3 240.4 57.5 221.2L183.4 95.3Z" />
            </clipPath>
            <clipPath id={id("rc")}>
              <path d="M328.6 95.3C313.8 80.5 289.8 80.5 275 95.3C260.2 110.1 260.2 134.1 275 148.9L382.1 256L275 363.1C260.2 377.9 260.2 401.9 275 416.7C289.8 431.5 313.8 431.5 328.6 416.7L454.5 290.8C473.7 271.6 473.7 240.4 454.5 221.2L328.6 95.3Z" />
            </clipPath>
          </defs>
          <g clipPath={`url(#${id("lc")})`}>
            <path
              d="M183.4 95.3C198.2 80.5 222.2 80.5 237 95.3C251.8 110.1 251.8 134.1 237 148.9L112 274L48 230L183.4 95.3Z"
              fill={`url(#${id("lt")})`}
            />
            <path
              d="M132 256L96 292C78 264 78 210 112 166C94 202 102 232 132 256Z"
              fill="#0722A8"
              opacity="0.4"
            />
            <path
              d="M112 166C84 204 94 234 130 256L237 363.1C251.8 377.9 251.8 401.9 237 416.7C222.2 431.5 198.2 431.5 183.4 416.7L57.5 290.8C34 267 36 226 66 196L112 166Z"
              fill={`url(#${id("lb")})`}
            />
          </g>
          <g clipPath={`url(#${id("rc")})`}>
            <path
              d="M328.6 416.7C313.8 431.5 289.8 431.5 275 416.7C260.2 401.9 260.2 377.9 275 363.1L400 238L464 282L328.6 416.7Z"
              fill={`url(#${id("rb")})`}
            />
            <path
              d="M380 256L416 220C434 248 434 302 400 346C418 310 410 280 380 256Z"
              fill="#B61C58"
              opacity="0.36"
            />
            <path
              d="M400 346C428 308 418 278 382 256L275 148.9C260.2 134.1 260.2 110.1 275 95.3C289.8 80.5 313.8 80.5 328.6 95.3L454.5 221.2C478 245 476 286 446 316L400 346Z"
              fill={`url(#${id("rt")})`}
            />
          </g>
        </>
      );

    case DelinoProduct.Gateway:
      return (
        <>
          <defs>
            <linearGradient
              id={id("a")}
              x1="145"
              y1="395"
              x2="365"
              y2="115"
              gradientUnits="userSpaceOnUse"
            >
              <stop offset="0%" stopColor="#0B22DC" />
              <stop offset="46%" stopColor="#1766F2" />
              <stop offset="78%" stopColor="#00DFC2" />
              <stop offset="100%" stopColor="#00EEB6" />
            </linearGradient>
            <linearGradient
              id={id("ar")}
              x1="340"
              y1="150"
              x2="340"
              y2="410"
              gradientUnits="userSpaceOnUse"
            >
              <stop offset="0%" stopColor="#00E8B6" />
              <stop offset="55%" stopColor="#06B8DF" />
              <stop offset="100%" stopColor="#186CF2" />
            </linearGradient>
            <linearGradient
              id={id("f")}
              x1="145"
              y1="190"
              x2="320"
              y2="145"
              gradientUnits="userSpaceOnUse"
            >
              <stop offset="0%" stopColor="#0824BE" />
              <stop offset="100%" stopColor="#0F4BE2" />
            </linearGradient>
            <linearGradient
              id={id("w")}
              x1="66"
              y1="262"
              x2="446"
              y2="286"
              gradientUnits="userSpaceOnUse"
            >
              <stop offset="0%" stopColor="#F8C862" />
              <stop offset="46%" stopColor="#FA8266" />
              <stop offset="100%" stopColor="#F2387B" />
            </linearGradient>
            <mask id={id("wm")}>
              <rect width="512" height="512" fill="white" />
              <rect x="129" y="150" width="86" height="270" fill="black" />
            </mask>
            <mask id={id("am")}>
              <rect width="512" height="512" fill="white" />
              <path
                d="M266 278C310 310 362 314 420 284"
                stroke="black"
                strokeWidth="78"
                strokeLinecap="round"
              />
            </mask>
            <clipPath id={id("ac")}>
              <path d="M172 410C154.3 410 140 395.7 140 378V218C140 153.9 191.9 102 256 102C320.1 102 372 153.9 372 218V378C372 395.7 357.7 410 340 410C322.3 410 308 395.7 308 378V218C308 189.3 284.7 166 256 166C227.3 166 204 189.3 204 218V378C204 395.7 189.7 410 172 410Z" />
            </clipPath>
          </defs>
          <path
            mask={`url(#${id("wm")})`}
            d="M92 260C148 214 198 220 248 264C298 308 354 316 420 284"
            stroke={`url(#${id("w")})`}
            strokeWidth="56"
            strokeLinecap="round"
          />
          <g mask={`url(#${id("am")})`}>
            <g clipPath={`url(#${id("ac")})`}>
              <rect
                x="140"
                y="102"
                width="232"
                height="308"
                fill={`url(#${id("a")})`}
              />
              <rect
                x="295"
                y="180"
                width="82"
                height="232"
                fill={`url(#${id("ar")})`}
              />
              <path
                d="M140 236C140 162 192 122 252 128C294 132 314 166 308 212C296 178 278 166 256 166C227 166 204 189 204 218V386H140V236Z"
                fill={`url(#${id("f")})`}
                opacity="0.52"
              />
            </g>
          </g>
        </>
      );

    case DelinoProduct.Accounts:
      return (
        <>
          <defs>
            <linearGradient
              id={id("ot")}
              x1="256"
              y1="88"
              x2="256"
              y2="205"
              gradientUnits="userSpaceOnUse"
            >
              <stop offset="0%" stopColor="#00EEB6" />
              <stop offset="52%" stopColor="#08B8EE" />
              <stop offset="100%" stopColor="#1668F2" />
            </linearGradient>
            <linearGradient
              id={id("ob")}
              x1="256"
              y1="145"
              x2="256"
              y2="424"
              gradientUnits="userSpaceOnUse"
            >
              <stop offset="0%" stopColor="#145AF2" />
              <stop offset="60%" stopColor="#1134E4" />
              <stop offset="100%" stopColor="#0B20CC" />
            </linearGradient>
            <linearGradient
              id={id("in")}
              x1="256"
              y1="160"
              x2="256"
              y2="346"
              gradientUnits="userSpaceOnUse"
            >
              <stop offset="0%" stopColor="#F8C660" />
              <stop offset="50%" stopColor="#FA8667" />
              <stop offset="100%" stopColor="#F45276" />
            </linearGradient>
            <clipPath id={id("oc")}>
              <path
                fillRule="evenodd"
                d="M245 100C245 91.5 236.5 86 229 89.5L136 130C121.5 136.5 113 151 113 167V244C113 330 176 393 246 421C252.5 423.6 259.5 423.6 266 421C336 393 399 330 399 244V167C399 151 390.5 136.5 376 130L283 89.5C275.5 86 267 91.5 267 100V114C267 128 276 140 289 144.5L349 167V244C349 304 306 350 256 373C206 350 163 304 163 244V167L223 144.5C236 140 245 128 245 114V100Z"
              />
            </clipPath>
            <clipPath id={id("ic")}>
              <path
                fillRule="evenodd"
                d="M256 160C276 160 326 172 328 198V248C328 295 295 330 256 346C217 330 184 295 184 248V198C186 172 236 160 256 160ZM256 212C242.7 212 232 222.7 232 236V261C232 275 244.5 288 256 294C267.5 288 280 275 280 261V236C280 222.7 269.3 212 256 212Z"
              />
            </clipPath>
          </defs>
          <g clipPath={`url(#${id("oc")})`}>
            <rect
              x="110"
              y="138"
              width="292"
              height="292"
              fill={`url(#${id("ob")})`}
            />
            <path
              d="M113 214C113 168 158 148 214 146V176L163 196V250C163 308 198 352 246 378L192 400C138 362 113 298 113 214Z"
              fill="#07169E"
              opacity="0.52"
            />
            <path
              d="M399 214C399 168 354 148 298 146V176L349 196V250C349 308 314 352 266 378L320 400C374 362 399 298 399 214Z"
              fill="#081CB4"
              opacity="0.34"
            />
            <path
              d="M168 322C212 378 278 394 342 364L256 426L180 388L168 322Z"
              fill="#0715A6"
              opacity="0.42"
            />
            <path
              d="M113 198C113 166 138 146 190 132L245 112V86L113 132V198Z"
              fill={`url(#${id("ot")})`}
            />
            <path
              d="M399 198C399 166 374 146 322 132L267 112V86L399 132V198Z"
              fill={`url(#${id("ot")})`}
            />
          </g>
          <g clipPath={`url(#${id("ic")})`}>
            <rect
              x="182"
              y="158"
              width="148"
              height="190"
              fill={`url(#${id("in")})`}
            />
            <path
              d="M256 160C284 178 292 214 278 250C298 232 308 196 296 172L256 160Z"
              fill="#E68848"
              opacity="0.32"
            />
            <path
              d="M184 246C194 216 220 202 250 212C222 218 206 240 212 272L184 246Z"
              fill="#DF4268"
              opacity="0.32"
            />
            <path
              d="M244 288C240 314 248 334 260 346L230 332C228 312 232 296 244 288Z"
              fill="#D83566"
              opacity="0.34"
            />
            <path
              d="M256 294C282 298 308 286 328 266L314 298C294 306 274 304 256 294Z"
              fill="#DF4868"
              opacity="0.28"
            />
          </g>
        </>
      );

    case DelinoProduct.OwnSand:
      return (
        <>
          <defs>
            <linearGradient
              id={id("fr")}
              x1="-36"
              y1="6"
              x2="-36"
              y2="216"
              gradientUnits="userSpaceOnUse"
            >
              <stop offset="0%" stopColor="#186AF4" />
              <stop offset="50%" stopColor="#0AB0EA" />
              <stop offset="100%" stopColor="#00EEB6" />
            </linearGradient>
            <linearGradient
              id={id("bk")}
              x1="-10"
              y1="205"
              x2="196"
              y2="-40"
              gradientUnits="userSpaceOnUse"
            >
              <stop offset="0%" stopColor="#0A8CE6" />
              <stop offset="48%" stopColor="#124CEB" />
              <stop offset="100%" stopColor="#091CC8" />
            </linearGradient>
            <linearGradient
              id={id("in")}
              x1="34"
              y1="54"
              x2="34"
              y2="174"
              gradientUnits="userSpaceOnUse"
            >
              <stop offset="0%" stopColor="#0CCAD8" />
              <stop offset="100%" stopColor="#1464F2" />
            </linearGradient>
            <g id={id("hl")}>
              <path
                d="M-34 24V132"
                stroke="black"
                strokeWidth="82"
                strokeLinecap="round"
              />
            </g>
            <mask id={id("bm")}>
              <rect x="-256" y="-256" width="512" height="512" fill="white" />
              <use href={`#${id("hl")}`} transform="rotate(0)" />
              <use href={`#${id("hl")}`} transform="rotate(120)" />
              <use href={`#${id("hl")}`} transform="rotate(240)" />
            </mask>
            <g id={id("ba")}>
              <path
                d="M-34 156C-34 210 14 234 56 208L174 140C196 127 208 103 208 78V-76C208 -90 192 -98 180 -90L142 -68V62C142 78 134 92 120 100L28 153C8 164 -16 158 -34 156Z"
                fill={`url(#${id("bk")})`}
              />
              <path
                d="M116 102C136 86 142 64 142 32V-30L178 -50V72C178 96 165 118 144 130L56 181C84 154 102 128 116 102Z"
                fill="#06149E"
                opacity="0.44"
              />
              <path
                d="M10 162V62C10 50 22 44 32 50L70 72V127L10 162Z"
                fill={`url(#${id("in")})`}
              />
              <path
                d="M10 162L70 127V150L26 175C16 174 10 169 10 162Z"
                fill="#0828B4"
                opacity="0.38"
              />
            </g>
            <g id={id("fa")}>
              <path
                d="M-66 150V24C-66 6.3 -51.7 -8 -34 -8C-16.3 -8 -2 6.3 -2 24V154C-2 184 22 204 52 190C24 220 -16 224 -44 205C-58 195 -66 174 -66 150Z"
                fill={`url(#${id("fr")})`}
              />
            </g>
          </defs>
          <g transform="translate(256,256) scale(0.95)">
            <g mask={`url(#${id("bm")})`}>
              <use href={`#${id("ba")}`} transform="rotate(0)" />
              <use href={`#${id("ba")}`} transform="rotate(120)" />
              <use href={`#${id("ba")}`} transform="rotate(240)" />
            </g>
            <use href={`#${id("fa")}`} transform="rotate(0)" />
            <use href={`#${id("fa")}`} transform="rotate(120)" />
            <use href={`#${id("fa")}`} transform="rotate(240)" />
          </g>
        </>
      );

    case DelinoProduct.SandRun:
      return (
        <>
          <defs>
            <linearGradient
              id={id("ot")}
              x1="120"
              y1="90"
              x2="395"
              y2="262"
              gradientUnits="userSpaceOnUse"
            >
              <stop offset="0%" stopColor="#00EEB2" />
              <stop offset="48%" stopColor="#0AAEEB" />
              <stop offset="100%" stopColor="#1240E8" />
            </linearGradient>
            <linearGradient
              id={id("ob")}
              x1="120"
              y1="422"
              x2="395"
              y2="254"
              gradientUnits="userSpaceOnUse"
            >
              <stop offset="0%" stopColor="#00EEB2" />
              <stop offset="50%" stopColor="#0A98EC" />
              <stop offset="100%" stopColor="#0E2AE0" />
            </linearGradient>
            <linearGradient
              id={id("if")}
              x1="175"
              y1="125"
              x2="175"
              y2="395"
              gradientUnits="userSpaceOnUse"
            >
              <stop offset="0%" stopColor="#F8C65E" />
              <stop offset="48%" stopColor="#FA8465" />
              <stop offset="100%" stopColor="#EE486D" />
            </linearGradient>
            <mask id={id("om")}>
              <rect width="512" height="512" fill="black" />
              <path
                d="M144 106L376 256L144 406"
                stroke="white"
                strokeWidth="68"
                strokeLinecap="round"
                strokeLinejoin="round"
              />
            </mask>
            <clipPath id={id("ic")}>
              <path d="M100 112C104 134 118 150 140 163L268 237C292 251 292 261 268 275L140 349C118 362 104 378 100 400V344C100 326 110 310 126 301L180 270C191 263.6 191 248.4 180 242L126 211C110 202 100 186 100 168V112Z" />
            </clipPath>
          </defs>
          <g mask={`url(#${id("om")})`}>
            <rect
              x="60"
              y="60"
              width="400"
              height="400"
              fill={`url(#${id("ob")})`}
            />
            <path
              d="M90 60H440V276L330 330C362 292 350 248 308 224L90 120V60Z"
              fill={`url(#${id("ot")})`}
            />
            <path
              d="M294 218C344 244 360 290 322 336L374 302C390 272 378 234 336 212L294 218Z"
              fill="#0718A8"
              opacity="0.46"
            />
          </g>
          <g clipPath={`url(#${id("ic")})`}>
            <rect
              x="96"
              y="108"
              width="200"
              height="296"
              fill={`url(#${id("if")})`}
            />
            <path
              d="M174 236C216 258 228 296 200 328L244 300C254 274 242 244 206 226L174 236Z"
              fill="#B81E52"
              opacity="0.38"
            />
            <path
              d="M98 110L276 226C296 240 296 268 272 282L214 316C236 286 226 254 190 234L98 182V110Z"
              fill="#F9C462"
              opacity="0.16"
            />
          </g>
        </>
      );

    case DelinoProduct.SandCrew:
      return (
        <>
          <defs>
            <linearGradient
              id={id("c")}
              x1="80"
              y1="335"
              x2="365"
              y2="110"
              gradientUnits="userSpaceOnUse"
            >
              <stop offset="0%" stopColor="#3E28E6" />
              <stop offset="52%" stopColor="#8C2CE0" />
              <stop offset="100%" stopColor="#E42EA6" />
            </linearGradient>
            <linearGradient
              id={id("ci")}
              x1="145"
              y1="295"
              x2="335"
              y2="160"
              gradientUnits="userSpaceOnUse"
            >
              <stop offset="0%" stopColor="#2E1EC8" />
              <stop offset="58%" stopColor="#6A22CC" />
              <stop offset="100%" stopColor="#A824B8" />
            </linearGradient>
            <linearGradient
              id={id("w")}
              x1="365"
              y1="110"
              x2="80"
              y2="335"
              gradientUnits="userSpaceOnUse"
            >
              <stop offset="0%" stopColor="#F2397A" />
              <stop offset="52%" stopColor="#FA7A68" />
              <stop offset="100%" stopColor="#F9C260" />
            </linearGradient>
            <linearGradient
              id={id("wi")}
              x1="335"
              y1="160"
              x2="145"
              y2="295"
              gradientUnits="userSpaceOnUse"
            >
              <stop offset="0%" stopColor="#D93268" />
              <stop offset="55%" stopColor="#EC5A68" />
              <stop offset="100%" stopColor="#F57A66" />
            </linearGradient>
            <clipPath id={id("uc")}>
              <path d="M119.5 391.2C84.2 355.5 64 307.6 64 256C64 150 150 64 256 64C308 64 354 84.5 375.5 118.5C390.5 142 383.5 176 358 192C338.5 204.2 313.5 204.5 294 192.5C282.8 185.6 269.8 181.5 256 181.5C214.9 181.5 181.5 214.9 181.5 256C181.5 269.8 185.2 282.6 191.6 293.6C174.5 301.5 158 311 145.5 322.5C135.8 303.2 130.5 281.2 130.5 258C130.5 188.6 186.6 132.5 256 132.5C283 132.5 308 140.8 328.8 155C335.5 159.5 344.2 157.4 347.8 150.2C351.2 143.4 348.6 135 341.8 130.8C316.8 115.4 287.4 106.5 256 106.5C173.4 106.5 106.5 173.4 106.5 256C106.5 289.2 117.2 319.8 135.2 344.8C125.6 359.4 119.8 375.2 119.5 391.2Z" />
            </clipPath>
          </defs>
          <g clipPath={`url(#${id("uc")})`}>
            <rect
              x="60"
              y="60"
              width="340"
              height="340"
              fill={`url(#${id("c")})`}
            />
            <circle cx="256" cy="256" r="127" fill={`url(#${id("ci")})`} />
            <path
              d="M168 232C182 178 244 150 302 174C324 184 344 186 364 176C346 202 310 206 282 190C252 174 212 184 192 212C176 234 174 260 184 286L158 304C150 280 158 256 168 232Z"
              fill="#2A149E"
              opacity="0.34"
            />
          </g>
          <g transform="rotate(180 256 256)" clipPath={`url(#${id("uc")})`}>
            <rect
              x="60"
              y="60"
              width="340"
              height="340"
              fill={`url(#${id("w")})`}
            />
            <circle cx="256" cy="256" r="127" fill={`url(#${id("wi")})`} />
            <path
              d="M168 232C182 178 244 150 302 174C324 184 344 186 364 176C346 202 310 206 282 190C252 174 212 184 192 212C176 234 174 260 184 286L158 304C150 280 158 256 168 232Z"
              fill="#B81E54"
              opacity="0.3"
            />
          </g>
        </>
      );

    case DelinoProduct.SandFlow:
      return (
        <>
          <defs>
            <linearGradient
              id={id("c")}
              x1="90"
              y1="435"
              x2="345"
              y2="75"
              gradientUnits="userSpaceOnUse"
            >
              <stop offset="0%" stopColor="#1E2CE8" />
              <stop offset="44%" stopColor="#0E8CF0" />
              <stop offset="76%" stopColor="#04CECE" />
              <stop offset="100%" stopColor="#00EEB4" />
            </linearGradient>
            <linearGradient
              id={id("w")}
              x1="175"
              y1="440"
              x2="430"
              y2="75"
              gradientUnits="userSpaceOnUse"
            >
              <stop offset="0%" stopColor="#F23B7A" />
              <stop offset="44%" stopColor="#FA7569" />
              <stop offset="76%" stopColor="#FAA263" />
              <stop offset="100%" stopColor="#F8C862" />
            </linearGradient>
            <clipPath id={id("cc")}>
              <path d="M98 444H134V332C134 282 174 247 226 247H264C324 247 362 204 362 146V67H344C316 67 300 90 300 118V146C300 172 280 186 254 186H216C136 186 72 246 72 328V418C72 432.4 83.6 444 98 444Z" />
            </clipPath>
            <clipPath id={id("wc")}>
              <path d="M414 67H378V179C378 229 338 264 286 264H248C188 264 150 307 150 365V444H168C196 444 212 421 212 393V365C212 339 232 325 258 325H296C376 325 440 265 440 183V93C440 78.6 428.4 67 414 67Z" />
            </clipPath>
          </defs>
          <g clipPath={`url(#${id("cc")})`}>
            <rect
              x="70"
              y="65"
              width="295"
              height="382"
              fill={`url(#${id("c")})`}
            />
            <path
              d="M72 330C78 276 130 242 206 247C154 256 134 294 134 338V444H72V330Z"
              fill="#0E20CC"
              opacity="0.44"
            />
            <path
              d="M300 146C296 190 268 230 226 247H270C308 232 324 196 324 152L300 146Z"
              fill="#0764C8"
              opacity="0.34"
            />
          </g>
          <g clipPath={`url(#${id("wc")})`}>
            <rect
              x="148"
              y="65"
              width="295"
              height="382"
              fill={`url(#${id("w")})`}
            />
            <path
              d="M212 365C216 321 244 281 286 264H242C204 279 188 315 188 359L212 365Z"
              fill="#C8265E"
              opacity="0.34"
            />
            <path
              d="M440 181C434 235 382 269 306 264C358 255 378 217 378 173V67H440V181Z"
              fill="#E86E4E"
              opacity="0.26"
            />
          </g>
        </>
      );

    case DelinoProduct.Console:
      return (
        <>
          <defs>
            <linearGradient
              id={id("c")}
              x1="88"
              y1="360"
              x2="360"
              y2="88"
              gradientUnits="userSpaceOnUse"
            >
              <stop offset="0%" stopColor="#0E28E0" />
              <stop offset="44%" stopColor="#1462F2" />
              <stop offset="76%" stopColor="#06B8E8" />
              <stop offset="100%" stopColor="#00EEB6" />
            </linearGradient>
            <linearGradient
              id={id("w")}
              x1="360"
              y1="88"
              x2="88"
              y2="360"
              gradientUnits="userSpaceOnUse"
            >
              <stop offset="0%" stopColor="#F1387B" />
              <stop offset="48%" stopColor="#FA8266" />
              <stop offset="100%" stopColor="#F9C862" />
            </linearGradient>
            <linearGradient
              id={id("k")}
              x1="202"
              y1="310"
              x2="310"
              y2="202"
              gradientUnits="userSpaceOnUse"
            >
              <stop offset="0%" stopColor="#1456F0" />
              <stop offset="52%" stopColor="#08B4EC" />
              <stop offset="100%" stopColor="#00EEB6" />
            </linearGradient>
            <clipPath id={id("ac")}>
              <path d="M164 84H344C362.8 84 378 99.2 378 118C378 136.8 362.8 152 344 152H184C166.3 152 152 166.3 152 184V344C152 362.8 136.8 378 118 378C99.2 378 84 362.8 84 344V164C84 119.8 119.8 84 164 84Z" />
            </clipPath>
            <clipPath id={id("kc")}>
              <rect x="200" y="200" width="112" height="112" rx="34" />
            </clipPath>
          </defs>
          <g clipPath={`url(#${id("ac")})`}>
            <rect
              x="80"
              y="80"
              width="304"
              height="304"
              fill={`url(#${id("c")})`}
            />
            <path
              d="M84 196C84 134 128 88 192 84H244C184 98 152 142 152 196V248C120 228 96 212 84 196Z"
              fill="#0722A8"
              opacity="0.34"
            />
            <path
              d="M84 260C106 244 130 238 152 246V380H84V260Z"
              fill="#06149E"
              opacity="0.28"
            />
          </g>
          <g transform="rotate(180 256 256)" clipPath={`url(#${id("ac")})`}>
            <rect
              x="80"
              y="80"
              width="304"
              height="304"
              fill={`url(#${id("w")})`}
            />
            <path
              d="M84 196C84 134 128 88 192 84H244C184 98 152 142 152 196V248C120 228 96 212 84 196Z"
              fill="#B81E54"
              opacity="0.34"
            />
            <path
              d="M84 260C106 244 130 238 152 246V380H84V260Z"
              fill="#A6184C"
              opacity="0.22"
            />
          </g>
          <g clipPath={`url(#${id("kc")})`}>
            <rect
              x="200"
              y="200"
              width="112"
              height="112"
              fill={`url(#${id("k")})`}
            />
            <path
              d="M200 264C226 238 268 232 312 248V312H200V264Z"
              fill="#071CA8"
              opacity="0.30"
            />
          </g>
        </>
      );

    case DelinoProduct.Delino:
    default:
      return (
        <>
          <defs>
            <linearGradient
              id={id("dm")}
              x1="120"
              y1="435"
              x2="248"
              y2="72"
              gradientUnits="userSpaceOnUse"
            >
              <stop offset="0%" stopColor="#0516C8" />
              <stop offset="38%" stopColor="#0C4CE6" />
              <stop offset="72%" stopColor="#08B8CE" />
              <stop offset="100%" stopColor="#00EEB8" />
            </linearGradient>
            <linearGradient
              id={id("df")}
              x1="20"
              y1="245"
              x2="178"
              y2="415"
              gradientUnits="userSpaceOnUse"
            >
              <stop offset="0%" stopColor="#0830C8" />
              <stop offset="55%" stopColor="#0614A6" />
              <stop offset="100%" stopColor="#040C94" />
            </linearGradient>
            <linearGradient
              id={id("lm")}
              x1="330"
              y1="74"
              x2="340"
              y2="446"
              gradientUnits="userSpaceOnUse"
            >
              <stop offset="0%" stopColor="#F7C766" />
              <stop offset="45%" stopColor="#F89566" />
              <stop offset="82%" stopColor="#F45473" />
              <stop offset="100%" stopColor="#F23B7B" />
            </linearGradient>
            <linearGradient
              id={id("lf")}
              x1="208"
              y1="446"
              x2="496"
              y2="394"
              gradientUnits="userSpaceOnUse"
            >
              <stop offset="0%" stopColor="#F23D7A" />
              <stop offset="46%" stopColor="#F66E6F" />
              <stop offset="100%" stopColor="#F9A660" />
            </linearGradient>
            <clipPath id={id("dc")}>
              <path d="M254 69C220 69 193 96 193 130V310C193 347 167 375 133 375C99 375 72 347 72 310C72 274 99 246 133 246H180V176H132C63 176 9 235 9 311C9 387 68 446 144 446C211 446 266 392 266 319V69H254Z" />
            </clipPath>
          </defs>
          <path
            d="M254 69C220 69 193 96 193 130V310C193 347 167 375 133 375C99 375 72 347 72 310C72 274 99 246 133 246H180V176H132C63 176 9 235 9 311C9 387 68 446 144 446C211 446 266 392 266 319V69H254Z"
            fill={`url(#${id("dm")})`}
          />
          <path
            clipPath={`url(#${id("dc")})`}
            d="M180 246H133C99 246 72 274 72 310C72 347 99 375 133 375C167 375 193 347 193 310V338C184 396 136 436 80 432C32 414 14 358 26 306C38 256 86 226 144 232L180 246Z"
            fill={`url(#${id("df")})`}
            opacity="0.88"
          />
          <path
            d="M280 372H497V386C497 419 470 446 437 446H192C236 430 268 404 280 372Z"
            fill={`url(#${id("lf")})`}
          />
          <path
            d="M280 74H292C324 74 350 100 350 132V318C350 388 296 446 218 446H192C250 426 280 374 280 302V74Z"
            fill={`url(#${id("lm")})`}
          />
          <path
            d="M350 318C350 368 320 412 276 434C308 410 326 372 326 326V372H350V318Z"
            fill="#DF376A"
            opacity="0.22"
          />
        </>
      );
  }
}

export interface DelinoBrandProps {
  /** Product name displayed after "Delino /", for example "Accounts". */
  product?: string;
  className?: string;
}

/** Brand lockup: service or Delino mark, "Delino" wordmark, and optional product label. */
export function DelinoBrand({ product, className }: DelinoBrandProps) {
  return (
    <span className={className ? `dui-brand ${className}` : "dui-brand"}>
      <DelinoLogoMark product={product} />
      <span className="dui-brand-wordmark">Delino</span>
      {product ? (
        <>
          <span className="dui-brand-divider" aria-hidden="true">
            /
          </span>
          <span className="dui-brand-product">{product}</span>
        </>
      ) : null}
    </span>
  );
}
