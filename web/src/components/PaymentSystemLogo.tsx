import { PAYMENT_SYSTEM_RU, chainCodeCondition } from "../lib";

// Payment systems as one-colour marks: they take the ink of the text around
// them, so several in one list stay quiet and both themes work. Paths come
// from svg-credit-card-payment-icons (see ACKNOWLEDGEMENTS.md).
const SBP_SIGN = "scale(.46667)";
const SBP_WORD = "translate(15.3 2.25) scale(.079167) translate(-358 -116)";
const MARKS: Record<string, { box: string; paths: { d: string; opacity?: number; transform?: string; evenOdd?: boolean }[] }> = {
  mir: {
    box: "42 151 698 197",
    paths: [
      { d: "M544.1,240.5v108h60v-64h68c28.6-0.2,52.9-18.5,62.1-44H544.1z" },
      { d: "M536.1,151.5c3.5,44.1,45.3,79,96.3,79c0.2,0,104.3,0,104.3,0 c0.8-4,1.2-8.2,1.2-12.5c0-36.6-29.5-66.2-66-66.5L536.1,151.5z" },
      { d: "M447.3,229.4l0-0.1L447.3,229.4c0.7-1.2,1.8-1.9,3.2-1.9c2,0,3.5,1.6,3.6,3.5l0,0 v116.5h60v-196h-60c-7.6,0.3-16.2,5.8-19.4,12.7L387,266.6c-0.1,0.4-0.3,0.8-0.5,1.2l0,0l0,0c-0.7,1-1.9,1.7-3.3,1.7 c-2.2,0-4-1.8-4-4v-114h-60v196h60v0c7.5-0.4,15.9-5.9,19.1-12.7l49-105.1C447.2,229.6,447.3,229.5,447.3,229.4L447.3,229.4z" },
      { d: "M223.3,232.8l-35.1,114.7H145L110,232.7c-0.3-1.8-1.9-3.2-3.9-3.2 c-2.2,0-3.9,1.8-3.9,3.9c0,0,0,0,0,0l0,114h-60v-196h51.5H109c11,0,22.6,8.6,25.8,19.1l29.2,95.5c1.5,4.8,3.8,4.7,5.3,0 l29.2-95.5c3.2-10.6,14.8-19.1,25.8-19.1h15.3h51.5v196h-60v-114c0,0,0,0,0-0.1c0-2.2-1.8-3.9-3.9-3.9 C225.2,229.5,223.6,230.9,223.3,232.8L223.3,232.8z" },
    ],
  },
  visa: {
    box: "60 143 660 214",
    paths: [{ d: "M489.823 143.111C442.988 143.111 401.134 167.393 401.134 212.256C401.134 263.706 475.364 267.259 475.364 293.106C475.364 303.989 462.895 313.731 441.6 313.731C411.377 313.731 388.789 300.119 388.789 300.119L379.123 345.391C379.123 345.391 405.145 356.889 439.692 356.889C490.898 356.889 531.19 331.415 531.19 285.784C531.19 231.419 456.652 227.971 456.652 203.981C456.652 195.455 466.887 186.114 488.122 186.114C512.081 186.114 531.628 196.014 531.628 196.014L541.087 152.289C541.087 152.289 519.818 143.111 489.823 143.111ZM61.3294 146.411L60.1953 153.011C60.1953 153.011 79.8988 156.618 97.645 163.814C120.495 172.064 122.122 176.868 125.971 191.786L167.905 353.486H224.118L310.719 146.411H254.635L198.989 287.202L176.282 167.861C174.199 154.203 163.651 146.411 150.74 146.411H61.3294ZM333.271 146.411L289.275 353.486H342.756L386.598 146.411H333.271ZM631.554 146.411C618.658 146.411 611.825 153.318 606.811 165.386L528.458 353.486H584.542L595.393 322.136H663.72L670.318 353.486H719.805L676.633 146.411H631.554ZM638.848 202.356L655.473 280.061H610.935L638.848 202.356Z" }],
  },
  mastercard: {
    box: "105 72 570 356",
    // Two whole circles: where they overlap the ink doubles into the third tone.
    paths: [
      { d: "M109.3 250a173.6 173.6 0 1 0 347.2 0a173.6 173.6 0 1 0 -347.2 0Z", opacity: 0.6 },
      { d: "M323.5 250a173.6 173.6 0 1 0 347.2 0a173.6 173.6 0 1 0 -347.2 0Z", opacity: 0.6 },
    ],
  },
  // The sign and the word are drawn in their own scales.
  sbp: {
    box: "0 0 38.81 14",
    paths: [
      { d: "M0 6.4l3.6 6.5v4L0 23.4z", opacity: 0.62, transform: SBP_SIGN },
      { d: "M13.9 10.6l3.4-2.1h6.9L13.8 14.9z", opacity: 0.62, transform: SBP_SIGN },
      { d: "M13.86 6.3l.02 8.8-3.7-2.28V0z", opacity: 0.85, transform: SBP_SIGN },
      { d: "M24.2 8.5h-6.9l-3.4-2.2L10.2 0z", opacity: 0.62, transform: SBP_SIGN },
      { d: "M13.9 23.5v-4.2l-3.7-2.2v12.8z", opacity: 0.85, transform: SBP_SIGN },
      { d: "M0 23.4l10.2-6.2-3.4-2.1-3.2 1.97z", opacity: 0.45, transform: SBP_SIGN },
      { d: "M17.3 21.3L3.6 12.9 0 6.4l24.2 14.9z", opacity: 1, transform: SBP_SIGN },
      { d: "M10.2 29.9l3.66-6.4 3.36-2.1 6.98-.1z", opacity: 0.62, transform: SBP_SIGN },
      { d: "M441 154L427 175C421 171 414 168 408 168C395 168 386 177 386 190C386 203 395 211 408 211C415 211 422 208 428 204L440 226C431 232 420 236 407 236C378 236 358 217 358 190C358 163 378 144 407 144C420 144 432 148 441 154Z", transform: SBP_WORD },
      { d: "M550 116L538 141H512C492 141 481 149 479 164C486 156 496 151 508 151C534 151 552 168 552 193C552 219 531 236 502 236C471 236 452 216 452 182C452 140 474 117 512 116ZM502 172C490 172 481 181 481 193C481 205 490 213 502 213C514 213 522 205 522 193C522 181 514 172 502 172Z", transform: SBP_WORD, evenOdd: true },
      { d: "M565 146H655V232H624V172H595V232H565Z", transform: SBP_WORD },
    ],
  },
};
// The wordmarks are lower than Mastercard's circles at the same visual weight.
const HEIGHT: Record<string, number> = { mir: 9, visa: 9, mastercard: 12, sbp: 14 };

// When a chain's code applies: the payment system as its mark, the rest in words.
export function CodeCondition({ c }: { c: Parameters<typeof chainCodeCondition>[0] }) {
  const rest = chainCodeCondition({ ...c, payment_system: undefined });
  if (!c.payment_system) return <>{rest}</>;
  // Half a pixel up: digits and capitals stand that much above the box's middle.
  return (
    <span className="relative -top-[0.5px] inline-flex items-center gap-1.5 align-middle">
      <PaymentSystemLogo system={c.payment_system} />
      {rest}
    </span>
  );
}

// `large` is for a tile that holds nothing but the mark.
export function PaymentSystemLogo({ system, large }: { system: string; large?: boolean }) {
  const mark = MARKS[system];
  const name = PAYMENT_SYSTEM_RU[system] ?? system;
  if (!mark) return <>{name}</>;
  const [, , w, h] = mark.box.split(" ").map(Number);
  const height = HEIGHT[system] * (large ? 1.375 : 1);
  return (
    <svg role="img" aria-label={name} viewBox={mark.box} height={height} width={(height * w) / h} fill="currentColor" className="block flex-none overflow-visible">
      <title>{name}</title>
      {mark.paths.map((p, i) => (
        <path key={i} d={p.d} opacity={p.opacity} transform={p.transform} fillRule={p.evenOdd ? "evenodd" : undefined} />
      ))}
    </svg>
  );
}
