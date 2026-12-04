import AppKit
import WebKit

struct NetFleetSidebarPageItem: Equatable {
    let id: String
    let title: String
    let symbolName: String
}

final class NetFleetSidebarSectionNode: NSObject {
    let title: String
    let items: [NetFleetSidebarLeafNode]

    init(title: String, items: [NetFleetSidebarLeafNode]) {
        self.title = title
        self.items = items
    }
}

final class NetFleetSidebarLeafNode: NSObject {
    let item: NetFleetSidebarPageItem

    init(_ item: NetFleetSidebarPageItem) {
        self.item = item
    }
}

@MainActor
final class NetFleetSidebarViewController: NSViewController, NSOutlineViewDataSource, NSOutlineViewDelegate {
    var onSelectPage: ((String) -> Void)?

    private let sections: [NetFleetSidebarSectionNode] = [
        NetFleetSidebarSectionNode(
            title: "策略与路由",
            items: [
                NetFleetSidebarLeafNode(NetFleetSidebarPageItem(id: "overview", title: "概览", symbolName: "house")),
                NetFleetSidebarLeafNode(NetFleetSidebarPageItem(id: "exits", title: "出口", symbolName: "point.topleft.down.curvedto.point.bottomright.up")),
                NetFleetSidebarLeafNode(NetFleetSidebarPageItem(id: "providers", title: "机场", symbolName: "airplane.departure")),
                NetFleetSidebarLeafNode(NetFleetSidebarPageItem(id: "regions", title: "地区", symbolName: "globe")),
            ]
        ),
        NetFleetSidebarSectionNode(
            title: "配置与诊断",
            items: [
                NetFleetSidebarLeafNode(NetFleetSidebarPageItem(id: "config", title: "配置", symbolName: "slider.horizontal.3")),
                NetFleetSidebarLeafNode(NetFleetSidebarPageItem(id: "events", title: "诊断", symbolName: "waveform.path.ecg")),
            ]
        ),
    ]

    private let outlineView = NSOutlineView()
    private var isSyncingSelection = false
    private(set) var currentPageID = "overview"

    override func loadView() {
        let scrollView = NSScrollView()
        scrollView.drawsBackground = false
        scrollView.hasVerticalScroller = true
        scrollView.autohidesScrollers = true
        scrollView.borderType = .noBorder

        let column = NSTableColumn(identifier: NSUserInterfaceItemIdentifier("SidebarColumn"))
        column.resizingMask = .autoresizingMask
        outlineView.addTableColumn(column)
        outlineView.outlineTableColumn = column
        outlineView.headerView = nil
        outlineView.style = .sourceList
        outlineView.rowSizeStyle = .default
        outlineView.floatsGroupRows = false
        outlineView.indentationPerLevel = 0
        outlineView.allowsEmptySelection = false
        outlineView.dataSource = self
        outlineView.delegate = self

        scrollView.documentView = outlineView
        self.view = scrollView
    }

    override func viewDidLoad() {
        super.viewDidLoad()
        outlineView.reloadData()
        for section in sections {
            outlineView.expandItem(section)
        }
        selectPage(id: currentPageID, notify: false)
    }

    func title(for pageID: String) -> String {
        for section in sections {
            if let match = section.items.first(where: { $0.item.id == pageID }) {
                return match.item.title
            }
        }
        return "概览"
    }

    func selectPage(id: String, notify: Bool = false) {
        for section in sections {
            if let leaf = section.items.first(where: { $0.item.id == id }) {
                currentPageID = id
                let row = outlineView.row(forItem: leaf)
                guard row >= 0 else { return }
                if outlineView.selectedRow != row {
                    isSyncingSelection = true
                    outlineView.selectRowIndexes(IndexSet(integer: row), byExtendingSelection: false)
                    isSyncingSelection = false
                }
                if notify {
                    onSelectPage?(id)
                }
                return
            }
        }
    }

    func outlineView(_ outlineView: NSOutlineView, numberOfChildrenOfItem item: Any?) -> Int {
        if item == nil {
            return sections.count
        }
        if let section = item as? NetFleetSidebarSectionNode {
            return section.items.count
        }
        return 0
    }

    func outlineView(_ outlineView: NSOutlineView, child index: Int, ofItem item: Any?) -> Any {
        if item == nil {
            return sections[index]
        }
        return (item as! NetFleetSidebarSectionNode).items[index]
    }

    func outlineView(_ outlineView: NSOutlineView, isItemExpandable item: Any) -> Bool {
        item is NetFleetSidebarSectionNode
    }

    func outlineView(_ outlineView: NSOutlineView, isGroupItem item: Any) -> Bool {
        item is NetFleetSidebarSectionNode
    }

    func outlineView(_ outlineView: NSOutlineView, shouldSelectItem item: Any) -> Bool {
        item is NetFleetSidebarLeafNode
    }

    func outlineView(_ outlineView: NSOutlineView, shouldShowOutlineCellForItem item: Any) -> Bool {
        false
    }

    func outlineView(_ outlineView: NSOutlineView, viewFor tableColumn: NSTableColumn?, item: Any) -> NSView? {
        if let section = item as? NetFleetSidebarSectionNode {
            let identifier = NSUserInterfaceItemIdentifier("SidebarGroupCell")
            let cell = (outlineView.makeView(withIdentifier: identifier, owner: self) as? NSTableCellView) ?? {
                let view = NSTableCellView()
                view.identifier = identifier
                let label = NSTextField(labelWithString: "")
                label.translatesAutoresizingMaskIntoConstraints = false
                label.font = .systemFont(ofSize: 11, weight: .semibold)
                label.textColor = .secondaryLabelColor
                label.lineBreakMode = .byTruncatingTail
                view.addSubview(label)
                view.textField = label
                NSLayoutConstraint.activate([
                    label.leadingAnchor.constraint(equalTo: view.leadingAnchor, constant: 4),
                    label.trailingAnchor.constraint(equalTo: view.trailingAnchor, constant: -4),
                    label.centerYAnchor.constraint(equalTo: view.centerYAnchor),
                ])
                return view
            }()
            cell.textField?.stringValue = section.title
            return cell
        }

        guard let leaf = item as? NetFleetSidebarLeafNode else { return nil }
        let identifier = NSUserInterfaceItemIdentifier("SidebarItemCell")
        let cell = (outlineView.makeView(withIdentifier: identifier, owner: self) as? NSTableCellView) ?? {
            let view = NSTableCellView()
            view.identifier = identifier

            let iconView = NSImageView()
            iconView.translatesAutoresizingMaskIntoConstraints = false
            iconView.imageScaling = .scaleProportionallyDown

            let label = NSTextField(labelWithString: "")
            label.translatesAutoresizingMaskIntoConstraints = false
            label.font = .systemFont(ofSize: 13, weight: .regular)
            label.lineBreakMode = .byTruncatingTail

            view.addSubview(iconView)
            view.addSubview(label)
            view.imageView = iconView
            view.textField = label

            NSLayoutConstraint.activate([
                iconView.leadingAnchor.constraint(equalTo: view.leadingAnchor, constant: 4),
                iconView.centerYAnchor.constraint(equalTo: view.centerYAnchor),
                iconView.widthAnchor.constraint(equalToConstant: 18),
                iconView.heightAnchor.constraint(equalToConstant: 18),

                label.leadingAnchor.constraint(equalTo: iconView.trailingAnchor, constant: 8),
                label.trailingAnchor.constraint(equalTo: view.trailingAnchor, constant: -6),
                label.centerYAnchor.constraint(equalTo: view.centerYAnchor),
            ])
            return view
        }()

        let config = NSImage.SymbolConfiguration(pointSize: 14, weight: .medium)
        cell.imageView?.image = NSImage(systemSymbolName: leaf.item.symbolName, accessibilityDescription: leaf.item.title)?
            .withSymbolConfiguration(config)
        cell.textField?.stringValue = leaf.item.title
        return cell
    }

    func outlineViewSelectionDidChange(_ notification: Notification) {
        guard !isSyncingSelection else { return }
        let row = outlineView.selectedRow
        guard row >= 0, let leaf = outlineView.item(atRow: row) as? NetFleetSidebarLeafNode else { return }
        guard leaf.item.id != currentPageID else { return }
        currentPageID = leaf.item.id
        onSelectPage?(leaf.item.id)
    }
}

@MainActor
final class NetFleetDetailViewController: NSViewController {
    private let webView: WKWebView

    init(webView: WKWebView) {
        self.webView = webView
        super.init(nibName: nil, bundle: nil)
    }

    @available(*, unavailable)
    required init?(coder: NSCoder) {
        fatalError("init(coder:) has not been implemented")
    }

    override func loadView() {
        let container = NSView()
        webView.translatesAutoresizingMaskIntoConstraints = false
        container.addSubview(webView)
        NSLayoutConstraint.activate([
            webView.topAnchor.constraint(equalTo: container.safeAreaLayoutGuide.topAnchor),
            webView.leadingAnchor.constraint(equalTo: container.leadingAnchor),
            webView.trailingAnchor.constraint(equalTo: container.trailingAnchor),
            webView.bottomAnchor.constraint(equalTo: container.bottomAnchor),
        ])
        self.view = container
    }
}
