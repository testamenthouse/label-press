"""Stand-in Shopify for local testing. Run: python3 dev/mock_shopify.py
Then start the app with LABEL_PRESS_TEST_SHOPIFY=http://127.0.0.1:9911 and a throwaway LABEL_PRESS_DATA.
Credentials it understands (store address: mock-store):
  goodid / goodsecret      client credentials succeed
  realstore / realsecret   client credentials refused (shop_not_permitted) -> browser approval flow
  otherorg / anything      shop_not_permitted, approval then fails HMAC (wrong secret)
  token shpat_legacy       legacy static token
Orders come back only for the most limited query (no customer, no fulfillmentOrders), which exercises the scope fallbacks.
Run with MOCK_FULL=1 to act like a store with every permission instead: the full order query answers, a second order
(#3002) is a pickup order, and the two pickup changes (ready for pickup, picked up) succeed and are printed to the
terminal. A second "ready" for the same order is refused the way Shopify refuses a repeat, and a picked-up order drops
out of the order list. Add MOCK_DENY_WRITE=1 to have those changes refused for lack of permission.
The shipping question (a query with fulfillments in it) is refused without MOCK_FULL=1. With it, and only when the
orders asked for are not just the unfulfilled ones, there are two shipped orders: #3003 (in transit, a USPS number with
a link) and #3004 (two shipments: one delivered with a UPS link, one with a number and no link, plus a canceled one that must not show).
Order #3001 carries an order note (for {note}) and ships to Mary Ann Recipient, whose first name is two words (for {recipient_first}); #3002 also holds a mug, an item with no weight in its size, and a tea tin weighed in grams.
Subscriptions (a query with sellingPlan in it) always answer: #3001 is a subscriber's first order, the coffee in #3002 is a
renewal while its mug and tea tin are one-time purchases, and #3003 holds a pre-order plan, which is not a subscription.
How often a plan delivers (a query for SellingPlan nodes) is refused without MOCK_FULL=1, so {delivery} stays blank; with it
the plan delivers every 2 weeks. Run with MOCK_NO_SUBS=1 to have the subscriptions question refused too.
"""
import json,sys,hmac,hashlib,time,os
FULL=os.environ.get('MOCK_FULL')=='1'; DENY_WRITE=os.environ.get('MOCK_DENY_WRITE')=='1'; READY=set(); PICKED=set()
from urllib.parse import urlparse, urlencode
REFRESH={'n':0}
from http.server import HTTPServer, BaseHTTPRequestHandler
from urllib.parse import parse_qs
class H(BaseHTTPRequestHandler):
    def log_message(self,*a): pass
    def do_GET(self):
        u=urlparse(self.path); q=parse_qs(u.query)
        if u.path=='/admin/oauth/authorize':
            if q.get('redirect_uri')!=['http://127.0.0.1:8737/auth/callback']:
                b=b'Oauth error invalid_request: The redirect_uri is not whitelisted'; self.send_response(400); self.send_header('Content-Length',str(len(b))); self.end_headers(); self.wfile.write(b); return
            p={'code':'authcode1','shop':'mock-store.myshopify.com','state':q['state'][0],'timestamp':str(int(time.time())),'host':'YWJj'}
            msg='&'.join(k+'='+p[k] for k in sorted(p)); p['hmac']=hmac.new(b'realsecret',msg.encode(),hashlib.sha256).hexdigest()
            self.send_response(302); self.send_header('Location',q['redirect_uri'][0]+'?'+urlencode(p)); self.end_headers(); return
        self.send_response(404); self.end_headers()
    def do_POST(self):
        body=self.rfile.read(int(self.headers.get('Content-Length') or 0)).decode()
        if self.path=='/admin/oauth/access_token':
            f=parse_qs(body)
            if f.get('client_id')==['goodid'] and f.get('client_secret')==['goodsecret'] and f.get('grant_type')==['client_credentials']:
                return self.out(200,{"access_token":"tok123","scope":"read_orders,read_products","expires_in":86399})
            if f.get('code')==['authcode1'] and f.get('client_secret')==['realsecret'] and f.get('expiring')==['1']:
                return self.out(200,{"access_token":"acc0","scope":"read_orders","expires_in":3600,"refresh_token":"shprt_0","refresh_token_expires_in":7776000})
            if f.get('grant_type')==['refresh_token']:
                if f.get('refresh_token')!=['shprt_%d'%REFRESH['n']]: return self.out(401,{"error":"invalid_request"})
                REFRESH['n']+=1; return self.out(200,{"access_token":"acc%d"%REFRESH['n'],"scope":"read_orders","expires_in":3600,"refresh_token":"shprt_%d"%REFRESH['n'],"refresh_token_expires_in":7776000})
            if f.get('client_id')==['realstore']:
                b=b'Oauth error shop_not_permitted: Client credentials cannot be performed on this shop.'; self.send_response(400); self.send_header('Content-Length',str(len(b))); self.end_headers(); self.wfile.write(b); return
            if f.get('client_id')==['otherorg']: return self.out(400,{"error":"shop_not_permitted","error_description":"Oauth error shop_not_permitted: Client credentials cannot be performed on this shop."})
            return self.out(400,{"error":"invalid_client"})
        if self.headers.get('X-Shopify-Access-Token') not in ('tok123','shpat_legacy','acc%d'%REFRESH['n']): return self.out(401,{"errors":"[API] Invalid API key or access token"})
        q=json.loads(body)['query']; v=json.loads(body).get('variables') or {}
        if q.lstrip().startswith('mutation'):
            if DENY_WRITE or not FULL: return self.out(200,{"data":None,"errors":[{"message":"Access denied for field. Required access: `write_merchant_managed_fulfillment_orders` access scope."}]})
            ready='fulfillmentOrderLineItemsPreparedForPickup' in q
            ids=[x['fulfillmentOrderId'] for x in (v['input'] if ready else v['fulfillment'])['lineItemsByFulfillmentOrder']]
            print('MUTATION','ready' if ready else 'picked',ids,'notifyCustomer=%s'%(None if ready else v['fulfillment'].get('notifyCustomer')),flush=True)
            if ready:
                if READY&set(ids): return self.out(200,{"data":{"fulfillmentOrderLineItemsPreparedForPickup":{"userErrors":[{"message":"The fulfillment order line items have already been prepared for pickup."}]}}})
                READY.update(ids); return self.out(200,{"data":{"fulfillmentOrderLineItemsPreparedForPickup":{"userErrors":[]}}})
            PICKED.update(ids); return self.out(200,{"data":{"fulfillmentCreate":{"fulfillment":{"id":"gid://shopify/Fulfillment/1"},"userErrors":[]}}})
        if 'currentAppInstallation' in q: return self.out(200,{"data":{"shop":{"name":"Mock Roasters"},"currentAppInstallation":{"accessScopes":[{"handle":"read_orders"},{"handle":"write_products"}]}}})
        if 'nodes(ids' in q:
            if not FULL: return self.out(200,{"data":None,"errors":[{"message":"Access denied for nodes field."}]})
            plans={"gid://shopify/SellingPlan/71":{"id":"gid://shopify/SellingPlan/71","category":"SUBSCRIPTION","deliveryPolicy":{"interval":"WEEK","intervalCount":2}},
                "gid://shopify/SellingPlan/72":{"id":"gid://shopify/SellingPlan/72","category":"PRE_ORDER","deliveryPolicy":{}}}
            return self.out(200,{"data":{"nodes":[plans.get(i) for i in v.get('ids') or []]}})
        if 'sellingPlan' in q:
            if os.environ.get('MOCK_NO_SUBS')=='1': return self.out(200,{"data":None,"errors":[{"message":"Access denied for sellingPlan field."}]})
            plan={"name":"Deliver every 2 weeks, 10% off","sellingPlanId":"gid://shopify/SellingPlan/71"}
            sub=lambda order,tags,lines:{"id":"gid://shopify/Order/%d"%order,"tags":tags,"lineItems":{"nodes":[{"id":"gid://shopify/LineItem/%d"%i,"sellingPlan":pl} for i,pl in lines]}}
            return self.out(200,{"data":{"orders":{"nodes":[sub(1,["Subscription","Subscription First Order"],[(11,plan)]),
                sub(2,["Subscription","Subscription Recurring Order"],[(21,plan),(22,None),(23,None)]),
                sub(3,[],[(31,{"name":"Pre-order, ships in March","sellingPlanId":"gid://shopify/SellingPlan/72"})]),sub(4,[],[(41,None)])],"pageInfo":{"hasNextPage":False,"endCursor":"x"}}}})
        if not FULL and ('fulfillmentOrders' in q or 'customer{' in q): return self.out(200,{"data":None,"errors":[{"message":"Access denied for field. Required access: scope."}]})
        if 'fulfillments(' in q:
            if not FULL: return self.out(200,{"data":None,"errors":[{"message":"Access denied for fulfillments field."}]})
            return self.out(200,{"data":{"orders":{"nodes":[{"id":"gid://shopify/Order/1","fulfillments":[]},
                {"id":"gid://shopify/Order/3","fulfillments":[{"status":"SUCCESS","displayStatus":"IN_TRANSIT","createdAt":"2026-11-27T16:00:00Z","deliveredAt":None,"trackingInfo":[{"company":"USPS","number":"9400111899223344556677","url":"https://tools.usps.com/go/TrackConfirmAction?tLabels=9400111899223344556677"}]}]},
                {"id":"gid://shopify/Order/4","fulfillments":[{"status":"SUCCESS","displayStatus":"DELIVERED","createdAt":"2026-11-24T16:00:00Z","deliveredAt":"2026-11-26T18:00:00Z","trackingInfo":[{"company":"UPS","number":"1Z999AA10123456784","url":"https://www.ups.com/track?tracknum=1Z999AA10123456784"}]},
                    {"status":"SUCCESS","displayStatus":"FULFILLED","createdAt":"2026-11-25T16:00:00Z","deliveredAt":None,"trackingInfo":[{"company":"Local Courier","number":"LC-55","url":None}]},
                    {"status":"CANCELLED","displayStatus":"CANCELED","createdAt":"2026-11-23T16:00:00Z","deliveredAt":None,"trackingInfo":[{"company":"USPS","number":"VOIDED","url":"https://example.com/voided"}]}]}],"pageInfo":{"hasNextPage":False,"endCursor":"x"}}}})
        if 'products(' in q: return self.out(200,{"data":{"products":{"nodes":[{"id":"gid://shopify/Product/7","title":"Single Origin: Mexico Chiapas","status":"ACTIVE","options":[{"name":"Grind Size","values":["Whole Bean","Medium Grind"]},{"name":"Size","values":["12 OZ","2 LB"]}]},{"id":"gid://shopify/Product/9","title":"Mug","status":"ACTIVE","options":[{"name":"Title","values":["Default Title"]}]},{"id":"gid://shopify/Product/10","title":"Tea Tin","status":"ACTIVE","options":[{"name":"Weight","values":["50 g","100 g"]}]}],"pageInfo":{"hasNextPage":False}}}})
        ORDERS={"data":{"orders":{"nodes":[{"id":"gid://shopify/Order/1","name":"#3001","createdAt":"2026-11-25T22:25:07Z","displayFulfillmentStatus":"UNFULFILLED","cancelledAt":None,"note":"Gift for Dad. Please leave out the receipt.","shippingAddress":{"name":"Mary Ann Recipient","firstName":"Mary Ann","city":"Springfield","provinceCode":"MO"},"lineItems":{"nodes":[{"id":"gid://shopify/LineItem/11","title":"Single Origin: Mexico Chiapas","currentQuantity":2,"variantTitle":"Whole Bean / Medium / 2 LB","product":{"id":"gid://shopify/Product/7"},"variant":{"selectedOptions":[{"name":"Grind Size","value":"Whole Bean"},{"name":"Size","value":"2 LB"}]}}]}}],"pageInfo":{"hasNextPage":False,"endCursor":"x"}}}}
        if FULL:
            n=ORDERS["data"]["orders"]["nodes"]; n[0]["fulfillmentOrders"]={"nodes":[{"id":"gid://shopify/FulfillmentOrder/501","status":"OPEN","deliveryMethod":{"methodType":"SHIPPING"}}]}; n[0]["customer"]={"displayName":"Carla Customer","firstName":"Carla","lastName":"Customer"}
            if "gid://shopify/FulfillmentOrder/502" not in PICKED: n.append({"id":"gid://shopify/Order/2","name":"#3002","createdAt":"2026-11-26T15:10:00Z","displayFulfillmentStatus":"UNFULFILLED","cancelledAt":None,"customer":{"displayName":"Pat Pickup","firstName":"Pat","lastName":"Pickup"},"shippingAddress":None,"fulfillmentOrders":{"nodes":[{"id":"gid://shopify/FulfillmentOrder/502","status":"OPEN","deliveryMethod":{"methodType":"PICK_UP"}}]},"lineItems":{"nodes":[{"id":"gid://shopify/LineItem/21","title":"Single Origin: Mexico Chiapas","currentQuantity":1,"variantTitle":"Whole Bean / Medium / 12 OZ","product":{"id":"gid://shopify/Product/7"},"variant":{"selectedOptions":[{"name":"Grind Size","value":"Whole Bean"},{"name":"Size","value":"12 OZ"}]}},{"id":"gid://shopify/LineItem/22","title":"Mug","currentQuantity":1,"variantTitle":None,"product":{"id":"gid://shopify/Product/9"},"variant":{"selectedOptions":[{"name":"Title","value":"Default Title"}]}},{"id":"gid://shopify/LineItem/23","title":"Tea Tin","currentQuantity":1,"variantTitle":"100 g","product":{"id":"gid://shopify/Product/10"},"variant":{"selectedOptions":[{"name":"Weight","value":"100 g"}]}}]}})
        if FULL and 'unfulfilled' not in (v.get('q') or ''):
            item=lambda i:{"nodes":[{"id":"gid://shopify/LineItem/%d"%i,"title":"Single Origin: Mexico Chiapas","currentQuantity":1,"variantTitle":"Whole Bean / Medium / 12 OZ","product":{"id":"gid://shopify/Product/7"},"variant":{"selectedOptions":[{"name":"Grind Size","value":"Whole Bean"},{"name":"Size","value":"12 OZ"}]}}]}
            for num,name,who in ((3,"#3003","Sam Shipped"),(4,"#3004","Dee Delivered")):
                n.append({"id":"gid://shopify/Order/%d"%num,"name":name,"createdAt":"2026-11-2%dT12:00:00Z"%num,"displayFulfillmentStatus":"FULFILLED","cancelledAt":None,"customer":{"displayName":who,"firstName":who.split()[0],"lastName":who.split()[1]},"shippingAddress":{"name":who,"city":"Springfield","provinceCode":"MO"},"fulfillmentOrders":{"nodes":[{"id":"gid://shopify/FulfillmentOrder/50%d"%num,"status":"CLOSED","deliveryMethod":{"methodType":"SHIPPING"}}]},"lineItems":item(num*10+1)})
        return self.out(200,ORDERS)
    def out(self,code,obj):
        b=json.dumps(obj).encode(); self.send_response(code); self.send_header('Content-Type','application/json'); self.send_header('Content-Length',str(len(b))); self.end_headers(); self.wfile.write(b)
HTTPServer(('127.0.0.1',9911),H).serve_forever()
