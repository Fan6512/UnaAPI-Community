import { redirect } from "next/navigation";

export default async function CheckoutPage() {
  redirect("/console/billing#recharge");
}
