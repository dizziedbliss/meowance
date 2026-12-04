/** The way out when we keep failing: the college's own portal. Shows from the 2nd failure in a row. */
export function PortalLink({ fails }: { fails: number }) {
  if (fails < 2) return null;
  return (
    <a
      href="https://mceparents.contineo.in/parents/"
      target="_blank"
      rel="noreferrer"
      className="mt-1 inline-block text-sm text-orange underline underline-offset-4 hover:text-orange-hi"
    >
      still broken? just use the college portal rn →
    </a>
  );
}
