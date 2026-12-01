# Label Press

Prints a label for every bag in your Shopify orders, on your own label printer, with your own label designs and the customer's details filled in. Made for small coffee roasters.

![The Print tab: your unfulfilled orders, one label per bag](docs/print.png)

> **Label Press is for your own network only.**
> Run it on a Raspberry Pi or a computer in your shop or home, and open it from there. Do not put it on a web host, a cloud server, or anything else people can reach from the internet, and do not forward a port to it from your router. It was not built to be safe there: nothing it sends is encrypted, it has one shared password at most, and it keeps your Shopify connection in a plain file.

## Easy start on a Mac

The quickest way to try Label Press. About ten minutes, most of it waiting.

1. **Install [Docker Desktop](https://www.docker.com/products/docker-desktop/)** and open it. Wait until it says it is running. It is free for small businesses.
2. **Download Label Press.** On this page click the green **Code** button, then **Download ZIP**. Double-click the ZIP in your Downloads folder to unzip it.
3. **Open Terminal** (press Command+Space, type `Terminal`, press Return). Type `cd` and a space, drag the unzipped Label Press folder from Finder into the Terminal window, and press Return.
4. **Start it.** Paste this and press Return:

   ```
   docker compose up -d
   ```

   The first time takes a minute or two.
5. **Open [http://127.0.0.1:8737](http://127.0.0.1:8737)** in your web browser and bookmark it.

That is it. From now on Label Press starts by itself whenever Docker Desktop is open, and your bookmark brings it back. Next: [connect your Shopify store](#connect-your-shopify-store).

Run this way, only this Mac can open Label Press. When you want it always on and open to everyone in your shop, [put it on a Raspberry Pi](#set-it-up-on-a-raspberry-pi-recommended): download a backup from Setup on the Mac, restore it on the Pi, and connect Shopify there.

## What it does

- **One label per bag.** Each label is filled in from the order: the coffee, grind and size, the customer's name, the order number, "Bag 2 of 5", today's date, the note they left at checkout.
- **Your designs.** Lay out labels in your browser at any size: your artwork, text, images, shapes and QR codes. Give a product or a bag size its own label, or a front and a back.
- **Box labels and packing slips,** one per order.
- **What to roast.** Adds up the green coffee the ticked orders need, allowing for the weight lost in roasting, and prints it as a roast sheet.
- **Straight to the printer.** Sends labels to label printers on your network and slips to receipt printers, or prints through your computer's usual print dialog.
- **Subscriptions, pickups and shipping.** Subscription orders are marked and can get their own labels. Pickup orders can be marked ready and picked up. Shipped orders link to the carrier's tracking page.
- **Yours.** Your designs, settings and orders stay on your own Pi or computer.

Apart from marking a pickup order ready or picked up, Label Press only reads from your store. It never changes anything else in Shopify.

## A look around

**Proofs.** The eye on an order shows exactly what will print for it, label by label.

![Proofs for one order](docs/proofs.png)

**What to roast.** The green coffee the ticked orders need.

![What to roast](docs/roast.png)

**Labels.** Lay out a label and see it filled in from a real order as you work.

![The label editor](docs/editor.png)

**Products.** Which label each product gets. A mug can get none.

![The Products tab](docs/products.png)

**Setup.** Your store, your printers and the rest, in one place.

![The Setup tab](docs/setup.png)

## What you need

- A Shopify store you own.
- A label printer. A receipt printer for packing slips is optional.
- Somewhere to run it, on the same network as your printers:
  - **A Raspberry Pi 4 or later (recommended).** It is always on, everyone on your network can open Label Press from their own computer, and Label Press can look for your printers itself.
  - **Or your own computer, with Docker.** Good for trying it out; on a Mac, see [Easy start on a Mac](#easy-start-on-a-mac). Only that computer can open it, and only while Docker is running.

## Set it up on a Raspberry Pi (recommended)

You need a Raspberry Pi 4 or later, its power supply and a microSD card.

1. **Put Raspberry Pi OS on the card** with [Raspberry Pi Imager](https://www.raspberrypi.com/software/). Choose **Raspberry Pi OS (64-bit)**. When Imager offers to change the settings, do it:
   - Give the Pi a name, like `labels`. This becomes its address: `http://labels.local`.
   - Set a username and a password.
   - Enter your Wi-Fi name and password, unless you will plug the Pi into your router with a cable.
   - Turn on SSH, so you can reach it from your own computer.
2. **Start the Pi.** Put the card in, plug it in, and give it a few minutes.
3. **Open a terminal on the Pi.** From your own computer, open Terminal (on Windows, PowerShell) and type this, with your own username and the name you gave the Pi:

   ```
   ssh yourname@labels.local
   ```

4. **Install Label Press.** Type these one at a time:

   ```
   sudo apt update && sudo apt install -y git
   git clone https://github.com/testamenthouse/label-press.git
   cd label-press
   sudo sh pi/install.sh
   ```

   The last one takes a few minutes the first time. When it finishes it shows the address to open.
5. **Open that address,** for example **http://labels.local**, in a web browser on any computer on your network, and bookmark it.
6. **Set a password.** Click **Setup**, and under Password choose one. Everyone types it once on each computer.

From then on Label Press starts by itself whenever the Pi is on.

**To update:** open a terminal on the Pi again and type

```
cd label-press && git pull && sudo sh pi/install.sh
```

Your designs, settings and Shopify connection are kept.

## Or run it on your own computer

On a Mac, follow [Easy start on a Mac](#easy-start-on-a-mac) at the top. On Windows or Linux the steps are the same, with one difference: open your terminal in the unzipped folder your own way. On Windows, open the folder in File Explorer, right-click an empty part of it, and choose **Open in Terminal**.

Whichever computer it is:

- **To update:** replace everything in the folder except `data`, then type `docker compose up -d --build`.
- **To stop it:** type `docker compose down`. `docker compose up -d` starts it again.
- Only that computer can open Label Press, and only while Docker Desktop is running.

## Connect your Shopify store

This takes about ten minutes, once. You make a small private app in your own Shopify account, and that app is what lets Label Press read your orders. Nobody else can use it and it is not listed anywhere.

Open Label Press and click **Setup** first: its Shopify panel shows these same steps with a **Copy** button beside each thing you need to paste.

**Before you start**

- Sign in to Shopify as the **owner** of the store.
- Know your store's address that ends in `.myshopify.com`. It is not your own website address. You can find it in your Shopify admin under **Settings**, then **Domains**.

**The steps**

1. Open the [Shopify Dev Dashboard](https://dev.shopify.com), signed in as the store's owner. If Shopify asks you to choose an organization, choose the one your store belongs to.
2. Click **Apps**, then **Create app**. Choose **Start from Dev Dashboard**, name it `Label Press`, and click **Create**.
3. On the app's **Versions** page, fill in three things:
   - **App URL:** paste the address Label Press shows in Setup.
   - **Redirect URLs** (Shopify may call it Allowed redirection URLs): paste the second address Label Press shows in Setup.
   - **Scopes:** paste this line.

     ```
     read_orders,read_products,read_customers,read_merchant_managed_fulfillment_orders,write_merchant_managed_fulfillment_orders
     ```

   Then click **Release**.
4. Open the app and click **Install app** on the **Installs** card. Pick your store and click **Install**.
5. Open the app's **Settings**. On the **Credentials** card, copy the **Client ID** and the **Client secret**.
6. Back in Label Press, under Shopify in **Setup**, type your store address, paste the Client ID and the Client secret, and click **Connect**.

It should now say **Connected to** and your store's name, and your unfulfilled orders appear on the Print tab.

**What the scopes let Label Press do**

| Scope | What it is for |
| --- | --- |
| `read_orders` | Your orders. Needed. |
| `read_products` | Your products and their options, such as grind and size. Needed. |
| `read_customers` | The customer's name. Without it, the name comes from the shipping address. |
| `read_merchant_managed_fulfillment_orders` | Telling pickup orders from shipped ones. Without it, pickup is guessed. |
| `write_merchant_managed_fulfillment_orders` | Marking a pickup order ready and picked up. This is the only thing Label Press ever changes in your store. Leave it out and those two buttons will not work; everything else will. |

**If it does not connect**

- **Shopify will not connect from the Client ID and secret alone, or says "Client credentials cannot be performed on this shop".** Shopify only allows this kind of connection when the app and the store belong to the same Shopify organization. Check that you made the app while signed in as the store's owner, in the organization your store belongs to, and that you installed the app on that store (step 4).
- **Shopify asks you to approve Label Press in your browser.** Click the approve button. When Label Press runs on the computer you are sitting at, you land back in Setup, connected. On a Raspberry Pi the page you are sent back to cannot load, because it points at your own computer and not at the Pi. [SPEC.md](SPEC.md) lists the ways around that under "Running without Docker".
- **Shopify shows an error about a redirect address.** Go back to step 3 and check that the Redirect URL is exactly the one Label Press shows.
- **Setup says the connection is not allowed to read something.** Add the missing scope on the app's Versions page, click **Release**, and approve the change on your store. Then click **Check connection** in Setup.
- **You already have an older access token** that starts with `shpat_`, from an app made in the Shopify admin before 2026. In Setup, click **I already have an older access token** and paste it, in place of steps 1 to 5. Shopify no longer lets anyone make new ones.

**Keep the Client secret to yourself.** It is as good as a password to your orders. Label Press saves it on your own Pi or computer and nowhere else, and it is left out of backups. **Disconnect** in Setup forgets it.

## Add your printers and make your labels

1. **Add your printers.** Under Printers in Setup, click **Find printers** and add the ones it lists. If it finds nothing, which is always the case when Label Press runs in Docker Desktop, type the printer's address instead (a number like `192.168.1.50`, shown in the printer's own app or your Wi-Fi router's list of devices) and click **Add printer**. Label Press works out what kind it is. Add as many as you have: a label printer, a receipt printer for packing slips, and so on. You can skip this and print through your computer's usual print dialog instead.
2. **Make your labels.**
   - **Labels:** create a design, set its size in inches, upload your label artwork as a PNG, and drag the text where you want it. You can also add rectangles, ovals and lines: drag a shape's corner to stretch it, and hold Shift to keep its proportions. **Add QR code** puts a code on the label that opens a link when a phone scans it; type the link, leave a little blank space around the code, and scan a test print before a big run. Made a mistake? The two arrows beside Duplicate undo and redo your changes, and so do Command+Z on a Mac or Control+Z on Windows.
   - **Products:** choose which design each product gets. You can give one variant, like a bag size, its own design. If a bag takes two labels, like a front and a back, click the plus beside its label to add the second.
   - **Packing slips:** optional. Design a slip that prints once per order, with the items and the shipping address. Use `{checklist}` in place of `{items}` to print a box to tick beside each item.
   - **Box labels:** optional. In **Labels**, click **New box label** to design a label for the outside of an order's box. It is a label like the others, at any size, for your label printer, but it prints once per order and fills in the order's details: who it is for, the address, the items. On the Print tab each order then has a **Box label** line under its items, where you choose its box label or **No box label**. Under **Defaults** in Setup you choose the box label every order starts with, and the packing slip that prints.
   - **Print:** your unfulfilled orders appear with one label per bag. Click the eye on an order to see what will print for it. **Print** opens a short list of what can print for the ticked orders: the roast sheet, labels, box labels and packing slips. Tick the ones you want and press Print there; your ticks are remembered. If one label jams or tears, open the eye again and click the printer icon under that label to print just that one.

   Each design has a **Printer** box. Choose which printer it goes to, or leave it on "This computer's print dialog".

Use **Test print** on a design before your first real run.

## Good to know

- **What to roast** on the Print tab adds up the coffee the ticked orders need: the bags of each coffee, their roasted weight, and the green coffee to put in the roaster. Coffee loses weight as it roasts; it starts at 15%, and you can set your own number there. **Print** there prints the list. To lay it out like a packing slip, open it in the **Packing slips** tab: your fonts, your logo, and what it says for each coffee.
- **Order notes.** Put `{note}` on a label or a packing slip to print what the customer wrote at checkout.
- **Subscriptions.** If your store sells subscriptions, a subscription order shows a **Subscription** tag on the Print tab. `{plan}` prints the plan the bag was bought on and `{delivery}` prints how often it arrives, like "Subscription: Every 2 weeks"; both stay empty on a one-time purchase. On the Products tab, a rule's **Purchase** box gives subscription bags their own label, or a second one. And each text, image, shape and QR code has a **Print on** box, so a welcome line can print only on a subscriber's first order. First orders are recognized by the tags the Shopify Subscriptions app puts on its orders.
- **A password.** If other computers on your network can open Label Press, set a password under Password in Setup. Everyone then has to type it once on each computer. To change or remove it you need the current one.
- **Back up your work** from the Setup tab: **Download a backup** saves one file with your designs, artwork, rules, printers and text groups, and **Restore from a backup** puts it back. The backup does not include your Shopify connection.
- **Where your data is.** On a Raspberry Pi, in `/var/lib/label-press`. With Docker, in the `data` folder inside the Label Press folder; to move to a new computer, copy the whole folder.
- Label Press needs an internet connection to reach Shopify.

## If something goes wrong

- **The page will not load.** On a Pi, check that it is plugged in and on your network, and that your own computer is on the same network. With Docker, check that Docker Desktop is open.
- **The name does not work, like `labels.local`.** Use the Pi's number instead (your Wi-Fi router's list of devices shows it), such as `http://192.168.1.20`. Label Press only answers to the name and the numbers the Pi had when it was installed. If your router later gives the Pi a different number, type `sudo rm /etc/systemd/system/label-press.service && sudo sh pi/install.sh` in the `label-press` folder on the Pi so it learns the new one. Reserving the Pi's address in your router avoids this.
- **You forgot the password.** On a Pi, type `sudo rm /var/lib/label-press/password.json && sudo systemctl restart label-press`. With Docker, delete `password.json` from the `data` folder, then type `docker compose restart`. Label Press is then open again with everything else untouched, and you can set a new one.
- **A label printer prints across two labels or at the wrong size** through the print dialog. Add the printer in Setup and send to it directly; that way Label Press sends the exact label size.

## Before you rely on it

Label Press is young. It was built by a small roaster for its own orders and is shared as is, with no warranty and no promise of support. Some parts have been tested only against stand-in printers and a stand-in store, not on paper or against Shopify itself; [SPEC.md](SPEC.md) lists them under "Not yet proven on real hardware". Run a test print, and check your first real run label by label.

Label Press is not made by or affiliated with Shopify.

## For developers

One Go program using only the standard library, serving one `index.html` with no build step. [SPEC.md](SPEC.md) says how every part works and why.

```sh
go vet ./... && go test ./...
go run .                        # http://127.0.0.1:8737, saves to ./data
python3 dev/mock_shopify.py     # a stand-in Shopify store; see its first lines
```

## License

[GPL-3.0](LICENSE).
