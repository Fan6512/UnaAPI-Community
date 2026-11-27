import { PageFrame } from "@/components/page-frame";
import { WithdrawalsClient } from "@/components/referral/withdrawals-client";
import { requireAdminPrincipal } from "@/lib/session";

export const metadata = { title: "提现历史 — UnaAPI Admin" };

export default async function WithdrawalsPage() {
  await requireAdminPrincipal("admin");
  return (
    <PageFrame
      eyebrow="REFERRAL / WITHDRAWALS"
      title="提现历史"
      description="查看旧佣金提现历史。旧佣金审核与打款操作已停用，不在此页面发起资金操作。"
    >
      <WithdrawalsClient />
    </PageFrame>
  );
}
