package mysqlrepo

import (
 "context"
 "database/sql"
 "errors"
 "github.com/Fan6512/UnaAPI-Community/services/business-api/internal/wallet"
)

// Wallet is always locked first. Order rows are then locked by credit time/ID,
// shared by consumption, refund and withdrawal so none can spend the same yuan.
func (r *Repository) allocateOrdersTx(ctx context.Context,tx *sql.Tx,m wallet.Mutation,t wallet.Transaction) error {
 amount:=t.Sources.Recharge
 if amount==0{return nil}
 if m.Type==wallet.TransactionRecharge && m.FundingSource==wallet.FundingSourcePayment {
  if m.RelatedOrderID==nil{return wallet.ErrValidation}
  var user,status string;var cents int64
  if err:=tx.QueryRowContext(ctx,"SELECT user_id,status,amount FROM payment_orders WHERE id=? FOR UPDATE",*m.RelatedOrderID).Scan(&user,&status,&cents);err!=nil{return err}
  if cents<=0 || cents>int64(wallet.MaxAmount)/100 || user!=m.UserID || (status!="paid" && status!="credited") || wallet.Amount(cents)*100!=amount{return wallet.ErrInvalidFundingSource}
  _,err:=tx.ExecContext(ctx,"INSERT INTO payment_order_funds(order_id,user_id,credited_amount,available_amount,credited_at) VALUES(?,?,?,?,?)",*m.RelatedOrderID,m.UserID,amount.String(),amount.String(),m.CreatedAt)
  return err
 }
 if m.Type==wallet.TransactionFreeze || (m.Type==wallet.TransactionConsume && m.ConsumeFrom!=wallet.ScopeFrozen) {
  query:="SELECT order_id,CAST(available_amount AS CHAR) FROM payment_order_funds WHERE user_id=? AND available_amount>0"
  args:=[]any{m.UserID}
  if m.RelatedOrderID!=nil {query+=" AND order_id=?";args=append(args,*m.RelatedOrderID)}
  query+=" ORDER BY credited_at,order_id FOR UPDATE"
  rows,err:=tx.QueryContext(ctx,query,args...);if err!=nil{return err}
  type part struct{id string;amount wallet.Amount};var parts []part
  for rows.Next(){var id,raw string;if err=rows.Scan(&id,&raw);err!=nil{rows.Close();return err};a,e:=wallet.ParseAmount(raw);if e!=nil{rows.Close();return e};parts=append(parts,part{id,a})}
  err=rows.Err();rows.Close();if err!=nil{return err}
  remaining:=amount
  for _,p:=range parts {if remaining==0{break};a:=p.amount;if a>remaining{a=remaining};column:="consumed_amount";if m.Type==wallet.TransactionFreeze{column="reserved_amount"}
   res,e:=tx.ExecContext(ctx,"UPDATE payment_order_funds SET available_amount=available_amount-?,"+column+"="+column+"+? WHERE order_id=? AND available_amount>=?",a.String(),a.String(),p.id,a.String());if e!=nil{return e};n,e:=res.RowsAffected();if e!=nil{return e};if n!=1{return errors.New("available order funds changed")}
   if _,err=tx.ExecContext(ctx,"INSERT INTO payment_fund_allocations(transaction_no,order_id,amount) VALUES(?,?,?)",m.TransactionNo,p.id,a.String());err!=nil{return err};remaining-=a
  }
  if remaining!=0{return wallet.ErrInsufficientBalance};return nil
 }
 if m.Type==wallet.TransactionUnfreeze || m.Type==wallet.TransactionFreezeRefund || m.Type==wallet.TransactionOutflow || (m.Type==wallet.TransactionConsume && m.ConsumeFrom==wallet.ScopeFrozen) {
  if m.RelatedTransactionID==nil{return wallet.ErrValidation}
  var originalNo string
  if err:=tx.QueryRowContext(ctx,"SELECT transaction_no FROM transactions WHERE id=? AND user_id=? AND type='freeze'",*m.RelatedTransactionID,m.UserID).Scan(&originalNo);err!=nil{return err}
  rows,err:=tx.QueryContext(ctx,"SELECT a.order_id,CAST(a.amount-a.resolved_amount AS CHAR) FROM payment_fund_allocations a JOIN payment_order_funds f ON f.order_id=a.order_id WHERE a.transaction_no=? AND a.amount>a.resolved_amount ORDER BY f.credited_at,f.order_id FOR UPDATE",originalNo);if err!=nil{return err}
  type allocation struct{id,raw string};var all []allocation
  for rows.Next(){var a allocation;if err=rows.Scan(&a.id,&a.raw);err!=nil{rows.Close();return err};all=append(all,a)};err=rows.Err();rows.Close();if err!=nil{return err}
  remaining:=amount
  for _,a:=range all {if remaining==0{break};v,e:=wallet.ParseAmount(a.raw);if e!=nil{return e};if v>remaining{v=remaining};raw:=v.String();column:="available_amount";if m.Type==wallet.TransactionConsume{column="consumed_amount"};if m.Type==wallet.TransactionOutflow{column="withdrawn_amount";if m.FundingSource==wallet.FundingSourceRefund{column="refunded_amount"}}
   res,e:=tx.ExecContext(ctx,"UPDATE payment_order_funds SET reserved_amount=reserved_amount-?,"+column+"="+column+"+? WHERE order_id=? AND reserved_amount>=?",raw,raw,a.id,raw);if e!=nil{return e};n,e:=res.RowsAffected();if e!=nil{return e};if n!=1{return errors.New("reserved order funds changed")}
   res,e=tx.ExecContext(ctx,"UPDATE payment_fund_allocations SET resolved_amount=resolved_amount+? WHERE transaction_no=? AND order_id=? AND resolved_amount+?<=amount",raw,originalNo,a.id,raw);if e!=nil{return e};n,e=res.RowsAffected();if e!=nil{return e};if n!=1{return errors.New("order allocation changed")};remaining-=v
  }
  if remaining!=0{return wallet.ErrAmountOverflow}
 }
 return nil
}
