import { PublicRecharge } from "@/components/public-recharge";
export const metadata = { title: "充值码付款 · UnaAPI", robots: { index: false, follow: false }, referrer: "no-referrer" };
export default async function Page({ params }: { params: Promise<{ code: string }> }) { const { code } = await params; return <PublicRecharge initialCode={code} />; }
